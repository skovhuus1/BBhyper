package jobs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/network-engine"
)

const (
	CreateSharedPortGroup      = "network.portgroup.create-shared"
	MaxSharedPortGroupHosts    = 8
	sharedPortGroupUnconfirmed = "shared_port_group_unconfirmed"
	sharedPortGroupConflict    = "shared_port_group_conflict"
)

var (
	ErrSharedPortGroupPreview = errors.New("shared port group preview is missing or expired")
	ErrSharedPortGroupBusy    = errors.New("a port group operation has already reserved a selected VLAN")
	ErrSharedPortGroupScope   = errors.New("the selected hosts must support shared port groups and be reachable in the same cluster")
	ErrSharedPortGroupResume  = errors.New("the shared port group job is not awaiting recovery")
)

type SharedPortGroupHost struct {
	HostID string              `json:"hostId"`
	Plan   agent.PortGroupPlan `json:"plan"`
}

type SharedPortGroupPlan struct {
	ClusterID string                `json:"clusterId"`
	VLAN      uint16                `json:"vlan"`
	Name      string                `json:"name"`
	Hosts     []SharedPortGroupHost `json:"hosts"`
}

func (plan SharedPortGroupPlan) valid() bool {
	if !agent.ValidID(plan.ClusterID) || len(plan.Hosts) < 2 || len(plan.Hosts) > MaxSharedPortGroupHosts {
		return false
	}
	last := ""
	for _, host := range plan.Hosts {
		if !agent.ValidID(host.HostID) || host.HostID <= last || !host.Plan.Valid() || !host.Plan.Shared ||
			host.Plan.VLAN != plan.VLAN || host.Plan.Name != plan.Name {
			return false
		}
		last = host.HostID
	}
	return true
}

type SharedPortGroupPreview struct {
	SharedPortGroupPlan
	Token string `json:"previewToken"`
}

type sharedPortGroupReceipt struct {
	Plan      SharedPortGroupPlan
	ExpiresAt int64
}

func sharedPortGroupPreviewScope(actor auth.User, id string) string {
	return "shared-port-group-preview:" + actor.OrganizationID + ":" + actor.ID + ":" + id
}

func (s *Service) PreviewSharedPortGroup(ctx context.Context, actor auth.User, id string, hostIDs []string,
	group network.PortGroup, preview func(context.Context, string, string, string, agent.PortGroupChange) (agent.PortGroupPlan, error),
) (SharedPortGroupPreview, error) {
	change := agent.PortGroupChange{PortGroup: group, Shared: true}
	if !agent.ValidID(id) || !change.Valid() || len(hostIDs) < 2 || len(hostIDs) > MaxSharedPortGroupHosts {
		return SharedPortGroupPreview{}, ErrInvalid
	}
	hostIDs = slices.Clone(hostIDs)
	slices.Sort(hostIDs)
	for i, host := range hostIDs {
		if !agent.ValidID(host) || (i > 0 && host == hostIDs[i-1]) {
			return SharedPortGroupPreview{}, ErrInvalid
		}
	}
	plan := SharedPortGroupPlan{VLAN: group.VLAN, Name: group.Name, Hosts: make([]SharedPortGroupHost, len(hostIDs))}
	var err error
	plan.ClusterID, err = sharedPortGroupCluster(ctx, s.db, actor.OrganizationID, hostIDs)
	if err != nil {
		return SharedPortGroupPreview{}, err
	}
	var checks sync.WaitGroup
	failures := make([]error, len(hostIDs))
	for i, host := range hostIDs {
		checks.Go(func() {
			proposal, err := preview(ctx, actor.OrganizationID, host, id, change)
			plan.Hosts[i], failures[i] = SharedPortGroupHost{HostID: host, Plan: proposal}, err
		})
	}
	checks.Wait()
	for _, err := range failures {
		if err != nil {
			return SharedPortGroupPreview{}, err
		}
	}
	if !plan.valid() {
		return SharedPortGroupPreview{}, ErrSharedPortGroupScope
	}
	body, err := json.Marshal(sharedPortGroupReceipt{Plan: plan, ExpiresAt: time.Now().Add(10 * time.Minute).Unix()})
	if err != nil {
		return SharedPortGroupPreview{}, err
	}
	sealed, err := s.vault.Seal(sharedPortGroupPreviewScope(actor, id), body)
	if err != nil {
		return SharedPortGroupPreview{}, err
	}
	return SharedPortGroupPreview{SharedPortGroupPlan: plan, Token: base64.RawURLEncoding.EncodeToString(sealed)}, nil
}

// Host rows are scoped by the caller's organization. A matching VLAN number and name do not establish shared connectivity.
func sharedPortGroupCluster(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, org string, hosts []string) (string, error) {
	rows, err := db.Query(ctx, `SELECT COALESCE(cluster_id::text,''), status='reachable'
		AND capabilities @> '{"sharedPortGroups":true}'::jsonb
		FROM host_connections WHERE organization_id=$1 AND id=ANY($2::uuid[]) ORDER BY id FOR SHARE`,
		org, hosts)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	count, cluster := 0, ""
	for rows.Next() {
		var current string
		var available bool
		if err := rows.Scan(&current, &available); err != nil {
			return "", err
		}
		if !available || current == "" || (cluster != "" && current != cluster) {
			return "", ErrSharedPortGroupScope
		}
		cluster, count = current, count+1
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if count != len(hosts) {
		return "", ErrNotFound
	}
	return cluster, nil
}

func (plan SharedPortGroupPlan) hostIDs() []string {
	hosts := make([]string, len(plan.Hosts))
	for i, host := range plan.Hosts {
		hosts[i] = host.HostID
	}
	return hosts
}

func (s *Service) SubmitSharedPortGroup(ctx context.Context, actor auth.User, id, token string) (Job, error) {
	if !agent.ValidID(id) || len(token) == 0 || len(token) > 8192 {
		return Job{}, ErrSharedPortGroupPreview
	}
	encoded, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil {
		return Job{}, ErrSharedPortGroupPreview
	}
	body, err := s.vault.Open(sharedPortGroupPreviewScope(actor, id), encoded)
	if err != nil {
		return Job{}, ErrSharedPortGroupPreview
	}
	var receipt sharedPortGroupReceipt
	if json.Unmarshal(body, &receipt) != nil || !receipt.Plan.valid() {
		return Job{}, ErrSharedPortGroupPreview
	}
	plan := receipt.Plan
	var job Job
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var created bool
		var err error
		job, created, err = enqueue(ctx, tx, actor, plan.Hosts[0].HostID, id, CreateSharedPortGroup, plan)
		if err != nil || !created {
			return err
		}
		if receipt.ExpiresAt < time.Now().Unix() {
			return ErrSharedPortGroupPreview
		}
		return reserveSharedPortGroup(ctx, tx, actor.OrganizationID, id, plan)
	})
	return job, err
}

func reserveSharedPortGroup(ctx context.Context, tx pgx.Tx, org, id string, plan SharedPortGroupPlan) error {
	hosts := plan.hostIDs()
	cluster, err := sharedPortGroupCluster(ctx, tx, org, hosts)
	if err != nil {
		return err
	}
	if cluster != plan.ClusterID {
		return ErrSharedPortGroupScope
	}
	for _, host := range hosts {
		if err := lockPortGroup(ctx, tx, org, id, host, plan.VLAN, true); err != nil {
			return err
		}
	}
	return nil
}

func lockPortGroup(ctx context.Context, tx pgx.Tx, org, id, host string, vlan uint16, shared bool) error {
	number := strconv.Itoa(int(vlan))
	lock := "port-group:" + host + ":" + number
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", lock); err != nil {
		return err
	}
	var busy bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE organization_id=$1 AND id<>$2
		AND status IN ('queued','running','retrying') AND request->>'vlan'=$4::text AND
		((kind=$5 AND request->'hosts' @> jsonb_build_array(jsonb_build_object('hostId',$3::text))) OR
		($6 AND kind IN ('network.portgroup.create','network.portgroup.rename','network.portgroup.remove') AND host_id=$3::uuid)))`,
		org, id, host, number, CreateSharedPortGroup, shared).Scan(&busy)
	if err != nil {
		return err
	}
	if busy {
		return ErrSharedPortGroupBusy
	}
	return nil
}

func (s *Service) ResumeSharedPortGroup(ctx context.Context, actor auth.User, id string) error {
	if !agent.ValidID(id) {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var request []byte
		err := tx.QueryRow(ctx, `SELECT request FROM jobs WHERE id=$1 AND organization_id=$2
			AND kind=$3 AND status='recovery_required' FOR UPDATE`, id, actor.OrganizationID, CreateSharedPortGroup).Scan(&request)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSharedPortGroupResume
		}
		if err != nil {
			return err
		}
		var plan SharedPortGroupPlan
		if json.Unmarshal(request, &plan) != nil || !plan.valid() {
			return ErrInvalid
		}
		if err := reserveSharedPortGroup(ctx, tx, actor.OrganizationID, id, plan); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE jobs SET status='queued',error_code='',attempts=0,
			finished_at=NULL,available_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		if err := event(ctx, tx, id, "queued", ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs (organization_id,actor_id,subject_id,action,result)
			VALUES ($1,$2,$3,'network.portgroup.resume-shared','queued')`, actor.OrganizationID, actor.ID, id)
		return err
	})
}

type sharedPortGroupHostResult struct {
	HostID    string `json:"hostId"`
	Confirmed bool   `json:"confirmed"`
	ErrorCode string `json:"errorCode,omitempty"`
}

type sharedPortGroupResult struct {
	Generation string                      `json:"generation"`
	Hosts      []sharedPortGroupHostResult `json:"hosts"`
}

func (s *Service) createSharedPortGroup(ctx context.Context, job Job) (any, error) {
	var plan SharedPortGroupPlan
	if json.Unmarshal(job.Request, &plan) != nil || !plan.valid() || job.HostID != plan.Hosts[0].HostID {
		return nil, agent.VMError{Code: "invalid_port_group"}
	}
	cluster, err := sharedPortGroupCluster(ctx, s.db, job.OrganizationID, plan.hostIDs())
	if err != nil || cluster != plan.ClusterID {
		return nil, agent.VMError{Code: sharedPortGroupUnconfirmed}
	}
	ctx, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	result := sharedPortGroupResult{Generation: network.GroupRevision(job.ID),
		Hosts: make([]sharedPortGroupHostResult, len(plan.Hosts))}
	var group sync.WaitGroup
	for i, host := range plan.Hosts {
		group.Go(func() {
			receipt, err := s.applyPortGroup(ctx, job.OrganizationID, host.HostID, job.ID, host.Plan)
			status := sharedPortGroupHostResult{HostID: host.HostID, Confirmed: err == nil && receipt == host.Plan}
			if !status.Confirmed {
				status.ErrorCode = sharedPortGroupUnconfirmed
				var rejected agent.VMError
				if errors.As(err, &rejected) && (rejected.Code == "port_group_exists" || rejected.Code == "port_group_plan_changed") {
					status.ErrorCode = rejected.Code
				}
			}
			result.Hosts[i] = status
		})
	}
	group.Wait()
	unconfirmed := false
	for _, status := range result.Hosts {
		switch status.ErrorCode {
		case "port_group_exists", "port_group_plan_changed":
			return result, agent.VMError{Code: sharedPortGroupConflict}
		case sharedPortGroupUnconfirmed:
			unconfirmed = true
		}
	}
	if unconfirmed {
		return result, agent.VMError{Code: sharedPortGroupUnconfirmed}
	}
	return result, nil
}
