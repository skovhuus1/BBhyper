package jobs

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

const IPPermission = "network.portgroups.manage"

var ErrIPPermission = errors.New("network management required")
var ErrIPObserved = errors.New("address observed on a guest")
var ErrIPConflict = errors.New("address plan conflict")

type AddressPool struct {
	ID      string `json:"id,omitempty"`
	VLAN    uint16 `json:"vlan"`
	Subnet  string `json:"subnet"`
	First   string `json:"first"`
	Last    string `json:"last"`
	Gateway string `json:"gateway,omitempty"`
	DNS     string `json:"dns"`
}

// Keep uncertain operations reserved. A terminal failure must be followed
// by fresh inventory from the host with no VM before an explicit release.
const releaseFailedAddress = `EXISTS (
 SELECT 1 FROM jobs j JOIN host_connections h ON h.id=j.host_id
 WHERE j.id=r.vm_id AND j.organization_id=r.organization_id AND j.host_id=r.host_id
 AND j.status='failed' AND h.status='reachable' AND h.last_contact>j.finished_at
 AND NOT EXISTS (SELECT 1 FROM host_resources v WHERE v.host_id=r.host_id AND v.kind='vm' AND v.external_id=r.vm_id::text AND v.present)
)`

type Reservation struct {
	ID         string `json:"id"`
	Pool       string `json:"pool"`
	Host       string `json:"host"`
	Generation string `json:"generation,omitempty"`
	Address    string `json:"address"`
	Guest      string `json:"guest"`
	VM         string `json:"vm,omitempty"`
	Failed     bool   `json:"failed,omitempty"`
}
type AddressPlan struct {
	Pools        []AddressPool `json:"pools"`
	Reservations []Reservation `json:"reservations"`
}
type AddressChange struct {
	Action     string      `json:"action"`
	ID         string      `json:"id,omitempty"`
	Pool       AddressPool `json:"pool,omitempty"`
	Host       string      `json:"host,omitempty"`
	Guest      string      `json:"guest,omitempty"`
	Address    string      `json:"address,omitempty"`
	Generation string      `json:"generation,omitempty"`
}

func (p AddressPool) valid() bool {
	subnet, err := netip.ParsePrefix(p.Subnet)
	first, e1 := netip.ParseAddr(p.First)
	last, e2 := netip.ParseAddr(p.Last)
	if err != nil || e1 != nil || e2 != nil || p.ID != "" || p.VLAN < 1 || p.VLAN > 4094 || !subnet.Addr().Is4() || subnet != subnet.Masked() || subnet.Bits() < 1 || subnet.Bits() > 30 || first.Compare(last) > 0 {
		return false
	}
	gateway, _ := netip.ParseAddr(p.Gateway)
	if gateway.Compare(first) >= 0 && gateway.Compare(last) <= 0 {
		return false
	}
	for _, addr := range []netip.Addr{first, last} {
		if !subnet.Contains(addr) || !(&compute.UbuntuNetwork{Address: netip.PrefixFrom(addr, subnet.Bits()).String(), Gateway: p.Gateway, DNS: strings.Split(p.DNS, ",")}).Valid() {
			return false
		}
	}
	return true
}

func (s *Service) AddressPlan(ctx context.Context, user auth.User) (AddressPlan, error) {
	plan := AddressPlan{Pools: []AddressPool{}, Reservations: []Reservation{}}
	if !user.Can(IPPermission) {
		return plan, ErrIPPermission
	}
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text,vlan,subnet::text,host(first_ip),host(last_ip),coalesce(host(gateway),''),dns FROM address_pools WHERE organization_id=$1 ORDER BY vlan,first_ip`, user.OrganizationID)
		if err != nil {
			return err
		}
		plan.Pools, err = pgx.AppendRows(plan.Pools, rows, pgx.RowToStructByPos[AddressPool])
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT id::text,pool_id::text,host_id::text,generation,host(address),guest,coalesce(vm_id::text,''),`+releaseFailedAddress+` FROM address_reservations r WHERE organization_id=$1 ORDER BY vlan,address`, user.OrganizationID)
		if err != nil {
			return err
		}
		plan.Reservations, err = pgx.AppendRows(plan.Reservations, rows, pgx.RowToStructByPos[Reservation])
		return err
	})
	return plan, err
}

// Read all adapters, including secondary NICs on another host sharing a VLAN.
// The inventory is a collision guard, not a substitute for an external DHCP lease database.
func observedAddress(ctx context.Context, tx pgx.Tx, org, pool, ip string) error {
	var used bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(
 SELECT 1 FROM address_pools p JOIN host_connections h ON h.organization_id=p.organization_id
 JOIN host_resources v ON v.host_id=h.id AND v.kind='vm' AND v.present
 WHERE p.organization_id=$1 AND p.id=$2 AND
 ((v.observed_state->>'networkVlan'=p.vlan::text AND (v.observed_state->'networkObservedIps') ? $3::text)
 OR EXISTS (SELECT 1 FROM jsonb_array_elements(nullif(v.observed_state->'additionalNetworkAdapters','null'::jsonb)) nic
 WHERE nic->>'vlan'=p.vlan::text AND (nic->'observedIps') ? $3::text)))`, org, pool, ip).Scan(&used)
	if err != nil {
		return err
	}
	if used {
		return ErrIPObserved
	}
	return nil
}

// Serialize range checks and guest allocations in the same organization.
func lockAddresses(ctx context.Context, tx pgx.Tx, org string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('bbh:ipam:'||$1::text,0))`, org)
	return err
}

func (s *Service) ChangeAddresses(ctx context.Context, user auth.User, c AddressChange) error {
	if !user.Can(IPPermission) {
		return ErrIPPermission
	}
	org := user.OrganizationID
	if c.Action != "create" && !agent.ValidID(c.ID) {
		return ErrInvalid
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := lockAddresses(ctx, tx, org); err != nil {
			return err
		}
		var subject string
		var err error
		switch c.Action {
		case "create":
			p := c.Pool
			if !p.valid() {
				return ErrInvalid
			}
			err = tx.QueryRow(ctx, `INSERT INTO address_pools(organization_id,vlan,subnet,first_ip,last_ip,gateway,dns)
 SELECT $1,$2,$3::text::cidr,$4::text::inet,$5::text::inet,nullif($6::text,'')::inet,$7
 WHERE NOT EXISTS (SELECT 1 FROM address_pools WHERE organization_id=$1 AND vlan=$2 AND subnet && $3::text::cidr AND
 (subnet<>$3::text::cidr OR (first_ip<=$5::text::inet AND last_ip>=$4::text::inet) OR gateway IS DISTINCT FROM nullif($6::text,'')::inet))
 RETURNING id::text`, org, p.VLAN, p.Subnet, p.First, p.Last, p.Gateway, p.DNS).Scan(&subject)
		case "reserve":
			ip, e := netip.ParseAddr(c.Address)
			name := strings.TrimSpace(c.Guest)
			if e != nil || !ip.Is4() || !agent.ValidID(c.Host) || name == "" || len(name) > 160 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
				return ErrInvalid
			}
			if err := observedAddress(ctx, tx, org, c.ID, c.Address); err != nil {
				return err
			}
			err = tx.QueryRow(ctx, `INSERT INTO address_reservations(organization_id,vlan,pool_id,host_id,generation,address,guest)
 SELECT p.organization_id,p.vlan,p.id,h.id,$4,$5::text::inet,$6 FROM address_pools p
 JOIN host_connections h ON h.organization_id=p.organization_id
 WHERE p.organization_id=$1 AND p.id=$2 AND h.id=$3 AND h.status='reachable'
 AND $5::text::inet BETWEEN first_ip AND last_ip
 AND EXISTS (SELECT 1 FROM jsonb_array_elements(h.capabilities->'portGroups') g
 WHERE g->>'vlan'=p.vlan::text AND coalesce(g->>'generation','')=$4 AND coalesce(g->>'internetSharing','false')='false')
 ON CONFLICT DO NOTHING RETURNING id::text`, org, c.ID, c.Host, c.Generation, c.Address, name).Scan(&subject)
		case "release":
			err = tx.QueryRow(ctx, `DELETE FROM address_reservations r WHERE organization_id=$1 AND id=$2 AND (vm_id IS NULL OR `+releaseFailedAddress+`) RETURNING id::text`, org, c.ID).Scan(&subject)
		case "remove":
			err = tx.QueryRow(ctx, `DELETE FROM address_pools p WHERE organization_id=$1 AND id=$2 AND NOT EXISTS(SELECT 1 FROM address_reservations WHERE pool_id=p.id) RETURNING id::text`, org, c.ID).Scan(&subject)
		default:
			return ErrInvalid
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrIPConflict
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs(organization_id,actor_id,subject_id,action,result) VALUES($1,$2,$3,$4,'success')`, org, user.ID, subject, "network.ipam."+c.Action)
		return err
	})
}

// The caller has already checked job idempotency. Never bind a reservation
// outside the transaction that creates its provisioning job.
func bindAddress(ctx context.Context, tx pgx.Tx, user auth.User, host, id, guest string, vlan uint16, generation, address, gateway, dns string) error {
	if address == "" {
		return nil
	}
	prefix, err := netip.ParsePrefix(address)
	if err != nil || !prefix.Addr().Is4() {
		return ErrInvalid
	}
	org := user.OrganizationID
	if err := lockAddresses(ctx, tx, org); err != nil {
		return err
	}
	var pool AddressPool
	ip := prefix.Addr().String()
	err = tx.QueryRow(ctx, `SELECT id::text,subnet::text,coalesce(host(gateway),''),dns FROM address_pools
 WHERE organization_id=$1 AND vlan=$2 AND $3::text::inet BETWEEN first_ip AND last_ip`, org, vlan, ip).Scan(&pool.ID, &pool.Subnet, &pool.Gateway, &pool.DNS)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !user.Can(IPPermission) {
		return ErrIPPermission
	}
	if prefix.Masked().String() != pool.Subnet || pool.Gateway != gateway || pool.DNS != dns {
		return ErrIPConflict
	}
	if err := observedAddress(ctx, tx, org, pool.ID, ip); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE address_reservations SET vm_id=$1 WHERE organization_id=$2 AND pool_id=$3 AND host_id=$4 AND generation=$5 AND guest=$6 AND address=$7::text::inet AND vm_id IS NULL`, id, org, pool.ID, host, generation, guest, ip)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrIPConflict
	}
	return nil
}
