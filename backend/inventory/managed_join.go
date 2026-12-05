package inventory

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/nodejoin"
	update "virtualization-platform/update-engine"
)

var (
	ErrJoinDenied    = errors.New("managed host profile is unavailable or expired")
	ErrJoinPlacement = errors.New("managed host placement is unavailable")
)

type ManagedJoinTarget struct {
	Name         string `json:"name"`
	Address      string `json:"address"`
	DatacenterID string `json:"datacenterId"`
	ClusterID    string `json:"clusterId"`
}

type ManagedJoinPlacement struct {
	DatacenterID string `json:"datacenterId"`
	Datacenter   string `json:"datacenter"`
	ClusterID    string `json:"clusterId,omitempty"`
	Cluster      string `json:"cluster,omitempty"`
}

type ManagedJoinStatus struct {
	LaunchID   string     `json:"launchId"`
	Name       string     `json:"name"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	HostID     *string    `json:"hostId,omitempty"`
	EnrolledAt *time.Time `json:"enrolledAt,omitempty"`
	HostStatus string     `json:"hostStatus,omitempty"`
}

type PXEJoinStatus struct {
	ManagedJoinStatus
	SystemUUID     string `json:"systemUuid"`
	Version        string `json:"version"`
	Address        string `json:"address"`
	DatacenterID   string `json:"datacenterId"`
	ClusterID      string `json:"clusterId,omitempty"`
	TPMFingerprint string `json:"tpmFingerprint,omitempty"`
}

type joinDelivery struct {
	secret         string
	pxe            *nodejoin.PairingTarget
	tpmFingerprint string
}

type joinApproval struct {
	ManagedJoinTarget
	organization, actor, uuid, version, status string
	requested, enrolled                        bool
	expires                                    time.Time
	host, enrolledAgent                        string
	secret, nodeToken, nodeCertificate         []byte
}

func (s *Service) ManagedJoinPlacements(ctx context.Context, organization string) ([]ManagedJoinPlacement, error) {
	rows, err := s.db.Query(ctx, `SELECT d.id::text,d.name,COALESCE(c.id::text,''),COALESCE(c.name,'')
		FROM datacenters d LEFT JOIN host_clusters c ON c.datacenter_id=d.id AND c.organization_id=d.organization_id
		WHERE d.organization_id=$1 ORDER BY d.name,c.name,d.id,c.id`, organization)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ManagedJoinPlacement, error) {
		var placement ManagedJoinPlacement
		err := row.Scan(&placement.DatacenterID, &placement.Datacenter, &placement.ClusterID, &placement.Cluster)
		return placement, err
	})
}

func (s *Service) ManagedJoinStatuses(ctx context.Context, organization string, launches []string) ([]ManagedJoinStatus, error) {
	if len(launches) == 0 {
		return []ManagedJoinStatus{}, nil
	}
	rows, err := s.db.Query(ctx, `SELECT j.launch_id::text,j.name,j.expires_at,j.host_id::text,j.enrolled_at,COALESCE(h.status,'')
		FROM managed_node_joins j JOIN bmc_installer_launches l ON l.id=j.launch_id
		LEFT JOIN host_connections h ON h.id=j.host_id AND h.organization_id=l.organization_id
		WHERE l.organization_id=$1 AND j.launch_id::text=ANY($2)`, organization, launches)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ManagedJoinStatus, error) {
		var status ManagedJoinStatus
		err := row.Scan(&status.LaunchID, &status.Name, &status.ExpiresAt, &status.HostID, &status.EnrolledAt, &status.HostStatus)
		return status, err
	})
}

func (s *Service) IssueManagedJoin(ctx context.Context, actor auth.User, launchID string,
	target ManagedJoinTarget, origin, webTrust string) (nodejoin.Profile, error) {
	return s.issueManagedJoin(ctx, actor, launchID, target, origin, webTrust, joinDelivery{}, nil)
}

func (s *Service) IssueManagedJoinCode(ctx context.Context, actor auth.User, launchID string,
	target ManagedJoinTarget, origin, webTrust string, pxe *nodejoin.PairingTarget) (code string, expires time.Time, err error) {
	return s.issueManagedJoinCode(ctx, actor, launchID, target, origin, webTrust, pxe, nil)
}

// PrepareManagedBMCCode runs inside the launch transaction so the worker
// cannot see the BMC launch before its host profile is ready.
func (s *Service) PrepareManagedBMCCode(ctx context.Context, tx pgx.Tx, actor auth.User, launchID string,
	target ManagedJoinTarget, origin, webTrust string) (string, error) {
	code, _, err := s.issueManagedJoinCode(ctx, actor, launchID, target, origin, webTrust, nil, tx)
	return code, err
}

func (s *Service) issueManagedJoinCode(ctx context.Context, actor auth.User, launchID string,
	target ManagedJoinTarget, origin, webTrust string, pxe *nodejoin.PairingTarget, tx pgx.Tx) (code string, expires time.Time, err error) {
	secret, err := nodejoin.RandomSecret()
	if err != nil {
		return "", expires, err
	}
	code, err = nodejoin.PairingCode(origin, webTrust, secret)
	if err != nil {
		return "", expires, err
	}
	profile, err := s.issueManagedJoin(ctx, actor, launchID, target, origin, webTrust, joinDelivery{secret: secret, pxe: pxe}, tx)
	if err != nil {
		return "", expires, err
	}
	return code, profile.ExpiresAt, nil
}

func (s *Service) issueManagedJoin(ctx context.Context, actor auth.User, launchID string,
	target ManagedJoinTarget, origin, webTrust string, delivery joinDelivery, tx pgx.Tx) (nodejoin.Profile, error) {
	target.Name = strings.TrimSpace(target.Name)
	if !agent.ValidID(launchID) || !agent.ValidID(target.DatacenterID) ||
		(target.ClusterID != "" && !agent.ValidID(target.ClusterID)) ||
		target.Name == "" || len(target.Name) > 160 || strings.ContainsFunc(target.Name, unicode.IsControl) {
		return nodejoin.Profile{}, ErrInput
	}
	if _, ok := nodejoin.Address(target.Address); !ok {
		return nodejoin.Profile{}, ErrInput
	}
	controller, err := s.BootstrapController()
	if err != nil {
		return nodejoin.Profile{}, err
	}
	secret, err := nodejoin.RandomSecret()
	if err != nil {
		return nodejoin.Profile{}, err
	}
	digest, _ := nodejoin.SecretDigest(secret)
	p := nodejoin.Profile{Schema: 1, LaunchID: launchID, NodeAddress: target.Address,
		Origin: origin, WebTrust: webTrust, ControllerCert: string(controller), Secret: secret}
	automatic := tx != nil
	prepare := func(tx pgx.Tx) error {
		if err := prepareJoinInstallation(ctx, tx, actor, launchID, &p, delivery, automatic); err != nil {
			return err
		}
		if err := p.Validate(); err != nil {
			return err
		}
		if _, _, err := managedPlacement(ctx, tx, actor.OrganizationID, target); err != nil {
			return err
		}
		var deliveryDigest, deliveryPayload []byte
		if delivery.secret != "" {
			plain, err := json.Marshal(p)
			defer clear(plain)
			if err != nil {
				return err
			}
			if len(plain) > nodejoin.MaxProfileSize {
				return nodejoin.ErrProfile
			}
			hash, _ := nodejoin.SecretDigest(delivery.secret)
			deliveryDigest = hash[:]
			deliveryPayload, err = s.vault.Seal("node-join-delivery:"+launchID, plain)
			if err != nil {
				return err
			}
		}
		result, err := tx.Exec(ctx, `INSERT INTO managed_node_joins
			(launch_id,actor_id,datacenter_id,datacenter_organization_id,cluster_id,name,node_address,grant_digest,expires_at,delivery_digest,delivery_payload)
			VALUES ($1,$2,$3,$4,NULLIF($5,'')::uuid,$6,$7,$8,$9,$10,$11)
			ON CONFLICT (launch_id) DO UPDATE SET actor_id=EXCLUDED.actor_id,datacenter_id=EXCLUDED.datacenter_id,
				cluster_id=EXCLUDED.cluster_id,name=EXCLUDED.name,node_address=EXCLUDED.node_address,grant_digest=EXCLUDED.grant_digest,
				delivery_digest=EXCLUDED.delivery_digest,delivery_payload=EXCLUDED.delivery_payload,
				issued_at=now(),expires_at=EXCLUDED.expires_at
			WHERE managed_node_joins.enrolled_at IS NULL`,
			launchID, actor.ID, target.DatacenterID, actor.OrganizationID, target.ClusterID, target.Name, target.Address,
			digest[:], p.ExpiresAt, deliveryDigest, deliveryPayload)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return ErrExists
		}
		return audit(ctx, tx, actor, launchID, "node.join.issue", "approved")
	}
	if automatic {
		err = prepare(tx)
	} else {
		err = pgx.BeginFunc(ctx, s.db, prepare)
	}
	if err != nil {
		return nodejoin.Profile{}, err
	}
	return p, nil
}

func prepareJoinInstallation(ctx context.Context, tx pgx.Tx, actor auth.User, launchID string,
	profile *nodejoin.Profile, delivery joinDelivery, automatic bool) error {
	var bmcID any
	if pxe := delivery.pxe; pxe != nil {
		profile.SystemUUID = strings.ToLower(strings.TrimSpace(pxe.SystemUUID))
		profile.Version = strings.TrimSpace(pxe.Version)
		if !nodejoin.PhysicalID(profile.SystemUUID) || !update.ValidVersion(profile.Version) {
			return ErrInput
		}
		if delivery.tpmFingerprint != "" {
			if err := reservePXETPMIdentity(ctx, tx, launchID, profile, delivery.tpmFingerprint); err != nil {
				return err
			}
		}
	} else {
		var status string
		err := tx.QueryRow(ctx, `SELECT system_uuid::text,version,status
			FROM bmc_installer_launches WHERE id=$1 AND organization_id=$2 AND (registration_slot<>'')=$3 FOR UPDATE`,
			launchID, actor.OrganizationID, automatic).
			Scan(&profile.SystemUUID, &profile.Version, &status)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (status == "closed" || status == "failed")) {
			return ErrJoinDenied
		}
		if err != nil {
			return err
		}
		bmcID = launchID
	}
	_, err := tx.Exec(ctx, `INSERT INTO node_installer_registrations (id,organization_id,actor_id,bmc_launch_id,system_uuid,version,pxe_ek_sha256)
		VALUES ($1,$2,$3,$4,$5,$6,NULLIF($7,'')) ON CONFLICT (id) DO NOTHING`,
		launchID, actor.OrganizationID, actor.ID, bmcID, profile.SystemUUID, profile.Version, delivery.tpmFingerprint)
	if err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `SELECT now()+interval '24 hours' FROM node_installer_registrations
		WHERE id=$1 AND organization_id=$2 AND bmc_launch_id IS NOT DISTINCT FROM $3
		  AND system_uuid=$4 AND version=$5 AND ($3::uuid IS NOT NULL OR actor_id=$6)
		  AND pxe_ek_sha256 IS NOT DISTINCT FROM NULLIF($7,'')
		FOR UPDATE`, launchID, actor.OrganizationID, bmcID, profile.SystemUUID, profile.Version, actor.ID, delivery.tpmFingerprint).Scan(&profile.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrJoinDenied
	}
	return err
}

func (s *Service) PXEJoinStatuses(ctx context.Context, organization string) ([]PXEJoinStatus, error) {
	rows, err := s.db.Query(ctx, `SELECT j.launch_id::text,j.name,j.expires_at,j.host_id::text,j.enrolled_at,
		COALESCE(h.status,''),i.system_uuid::text,i.version,j.node_address,j.datacenter_id::text,COALESCE(j.cluster_id::text,''),COALESCE(i.pxe_ek_sha256,'')
		FROM node_installer_registrations i JOIN managed_node_joins j ON j.launch_id=i.id
		LEFT JOIN host_connections h ON h.id=j.host_id AND h.organization_id=i.organization_id
		WHERE i.organization_id=$1 AND i.bmc_launch_id IS NULL ORDER BY i.created_at DESC,i.id LIMIT 30`, organization)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (PXEJoinStatus, error) {
		var status PXEJoinStatus
		err := row.Scan(&status.LaunchID, &status.Name, &status.ExpiresAt, &status.HostID, &status.EnrolledAt,
			&status.HostStatus, &status.SystemUUID, &status.Version, &status.Address, &status.DatacenterID, &status.ClusterID, &status.TPMFingerprint)
		return status, err
	})
}

func (s *Service) ReadManagedJoinCode(ctx context.Context, secret string, target nodejoin.PairingTarget) ([]byte, error) {
	digest, ok := nodejoin.SecretDigest(secret)
	if !ok || !nodejoin.PhysicalID(target.SystemUUID) || !update.ValidVersion(target.Version) {
		return nil, ErrJoinDenied
	}
	var launchID string
	var sealed []byte
	err := s.db.QueryRow(ctx, `SELECT j.launch_id::text,j.delivery_payload
		FROM managed_node_joins j JOIN node_installer_registrations i ON i.id=j.launch_id
		LEFT JOIN bmc_installer_launches l ON l.id=i.bmc_launch_id
		WHERE j.delivery_digest=$1 AND j.expires_at>now() AND j.enrolled_at IS NULL AND j.grant_digest IS NOT NULL
		AND i.system_uuid=$2 AND i.version=$3 AND i.pxe_ek_sha256 IS NULL AND (i.bmc_launch_id IS NULL OR
		(l.power_requested_at IS NOT NULL AND l.status IN ('running','started','needs_check')))`,
		digest[:], target.SystemUUID, target.Version).Scan(&launchID, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrJoinDenied
	}
	if err != nil {
		return nil, err
	}
	return s.vault.Open("node-join-delivery:"+launchID, sealed)
}

func managedPlacement(ctx context.Context, tx pgx.Tx, org string, target ManagedJoinTarget) (datacenter, cluster string, err error) {
	err = tx.QueryRow(ctx, `SELECT name FROM datacenters WHERE id=$1 AND organization_id=$2 FOR UPDATE`,
		target.DatacenterID, org).Scan(&datacenter)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrJoinPlacement
	}
	if err != nil || target.ClusterID == "" {
		return datacenter, "", err
	}
	err = tx.QueryRow(ctx, `SELECT name FROM host_clusters WHERE id=$1 AND datacenter_id=$2 AND organization_id=$3 FOR UPDATE`,
		target.ClusterID, target.DatacenterID, org).Scan(&cluster)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrJoinPlacement
	}
	return datacenter, cluster, err
}

func managedApproval(ctx context.Context, query bootstrapQuery, launchID string, lock bool) (joinApproval, error) {
	statement := `SELECT i.organization_id::text,j.actor_id::text,i.system_uuid::text,i.version,COALESCE(l.status,'approved'),
		(i.bmc_launch_id IS NULL OR l.power_requested_at IS NOT NULL),
		j.name,j.node_address,j.datacenter_id::text,COALESCE(j.cluster_id::text,''),j.grant_digest,j.expires_at,j.enrolled_at IS NOT NULL,
		COALESCE(j.host_id::text,''),COALESCE(j.agent_id::text,''),j.agent_token_digest,j.agent_certificate_digest
		FROM managed_node_joins j JOIN node_installer_registrations i ON i.id=j.launch_id
		LEFT JOIN bmc_installer_launches l ON l.id=i.bmc_launch_id WHERE j.launch_id=$1`
	if lock {
		// Serialize against operator rotation in the same order as issuance.
		var id string
		err := query.QueryRow(ctx, `SELECT id::text FROM bmc_installer_launches WHERE id=$1
			AND id=(SELECT bmc_launch_id FROM node_installer_registrations WHERE id=$1) FOR UPDATE`, launchID).Scan(&id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return joinApproval{}, err
		}
		err = query.QueryRow(ctx, "SELECT id::text FROM node_installer_registrations WHERE id=$1 FOR UPDATE", launchID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return joinApproval{}, ErrJoinDenied
		}
		if err != nil {
			return joinApproval{}, err
		}
		statement += ` FOR UPDATE OF j`
	}
	var result joinApproval
	err := query.QueryRow(ctx, statement, launchID).Scan(&result.organization, &result.actor, &result.uuid, &result.version, &result.status,
		&result.requested, &result.Name, &result.Address, &result.DatacenterID, &result.ClusterID, &result.secret, &result.expires, &result.enrolled,
		&result.host, &result.enrolledAgent, &result.nodeToken, &result.nodeCertificate)
	if errors.Is(err, pgx.ErrNoRows) {
		return joinApproval{}, ErrJoinDenied
	}
	return result, err
}

func (j joinApproval) allows(digest [sha256.Size]byte) bool {
	return !j.enrolled && j.requested && slices.Contains([]string{"approved", "running", "started", "needs_check"}, j.status) &&
		time.Now().Before(j.expires) && subtle.ConstantTimeCompare(digest[:], j.secret) == 1
}

func claimedHost(j joinApproval, id string, token, certificate [sha256.Size]byte) (nodejoin.Receipt, error) {
	tokenMatch := subtle.ConstantTimeCompare(j.nodeToken, token[:])
	certMatch := subtle.ConstantTimeCompare(j.nodeCertificate, certificate[:])
	if j.host == "" || j.enrolledAgent != id || tokenMatch&certMatch != 1 {
		return nodejoin.Receipt{}, ErrJoinDenied
	}
	return nodejoin.Receipt{HostID: j.host}, nil
}

func (s *Service) ClaimManagedJoin(ctx context.Context, launchID, secret string, request nodejoin.Claim) (nodejoin.Receipt, error) {
	digest, valid := nodejoin.SecretDigest(secret)
	token, validToken := nodejoin.SecretDigest(request.Token)
	if !agent.ValidID(launchID) || !agent.ValidID(request.AgentID) || !valid || !validToken || len(request.Certificate) > 16<<10 {
		return nodejoin.Receipt{}, ErrJoinDenied
	}
	approval, err := managedApproval(ctx, s.db, launchID, false)
	if err != nil {
		return nodejoin.Receipt{}, err
	}
	if !approval.enrolled && !approval.allows(digest) {
		return nodejoin.Receipt{}, ErrJoinDenied
	}
	cert, err := nodejoin.Leaf(request.Certificate, x509.ExtKeyUsageServerAuth, approval.Address)
	if err != nil {
		return nodejoin.Receipt{}, ErrJoinDenied
	}
	certDigest := sha256.Sum256(cert.Raw)
	if approval.enrolled {
		return claimedHost(approval, request.AgentID, token, certDigest)
	}
	if !update.ValidVersion(approval.version) || !nodejoin.PhysicalID(approval.uuid) {
		return nodejoin.Receipt{}, ErrJoinDenied
	}
	endpoint := nodejoin.Endpoint(approval.Address)
	key := credential{Token: request.Token, TLS: strings.TrimSpace(request.Certificate)}
	snapshot, err := s.discover(ctx, endpoint, key)
	if err != nil {
		return nodejoin.Receipt{}, err
	}
	if snapshot.AgentID != request.AgentID || snapshot.Version != approval.version || snapshot.SystemUUID != approval.uuid ||
		!slices.ContainsFunc(snapshot.Resources, func(resource agent.Resource) bool {
			return resource.Kind == "host" && resource.ExternalID == snapshot.AgentID && resource.Status == "online"
		}) {
		return nodejoin.Receipt{}, ErrIdentity
	}
	var receipt nodejoin.Receipt
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		current, err := managedApproval(ctx, tx, launchID, true)
		if err != nil {
			return err
		}
		if current.enrolled {
			receipt, err = claimedHost(current, request.AgentID, token, certDigest)
			return err
		}
		if !current.allows(digest) || current.ManagedJoinTarget != approval.ManagedJoinTarget ||
			current.version != snapshot.Version || current.uuid != snapshot.SystemUUID {
			return ErrJoinDenied
		}
		dc, cluster, err := managedPlacement(ctx, tx, current.organization, current.ManagedJoinTarget)
		if err != nil {
			return err
		}
		actor := auth.User{ID: current.actor, OrganizationID: current.organization}
		id, err := s.insertHost(ctx, tx, actor, enrollment{name: current.Name, datacenter: dc, cluster: cluster,
			endpoint: endpoint, key: key, snapshot: snapshot})
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE managed_node_joins SET grant_digest=NULL,delivery_digest=NULL,delivery_payload=NULL,registration_media=NULL,
			host_id=$2,enrolled_at=now(),
			agent_id=$3,agent_token_digest=$4,agent_certificate_digest=$5 WHERE launch_id=$1`,
			launchID, id, snapshot.AgentID, token[:], certDigest[:])
		if err != nil {
			return err
		}
		receipt.HostID = id
		return audit(ctx, tx, actor, launchID, "node.join.complete", "registered")
	})
	return receipt, err
}
