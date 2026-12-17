package jobs

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/compute-engine"
)

type VMQuota struct {
	CPU    uint   `json:"vcpus"`
	Memory uint64 `json:"memoryMiB"`
	Disk   uint64 `json:"diskGiB"`
}
type ApprovedVM struct {
	ID    string `json:"id"`
	Host  string `json:"hostId"`
	Title string `json:"title"`
	VMQuota
	Image      compute.ExternalISO `json:"image"`
	VLAN       uint16              `json:"networkVlan"`
	Generation string              `json:"networkGeneration"`
	Start      bool                `json:"start"`
}
type Approval struct {
	Revision  string       `json:"revision"`
	Quota     VMQuota      `json:"quota"`
	Templates []ApprovedVM `json:"templates"`
}
type SelfServiceRequest struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	Template string `json:"templateId"`
	Name     string `json:"name"`
}
type SelfServiceVM struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}
type SelfServiceProfile struct {
	Approval
	Used VMQuota         `json:"used"`
	VMs  []SelfServiceVM `json:"vms"`
}

var ErrVMQuota = errors.New("VM quota exhausted")
var ErrVMApproval = errors.New("template approval required")

func (t ApprovedVM) request(name string) agent.VMRequest {
	return agent.VMRequest{Name: name, VCPUs: t.CPU, MemoryMiB: t.Memory, DiskGiB: t.Disk,
		ExternalISO: t.Image, NetworkVLAN: t.VLAN, NetworkGeneration: t.Generation, Start: t.Start}
}
func (q VMQuota) fits(used, add VMQuota) bool {
	return used.CPU <= q.CPU && used.Memory <= q.Memory && used.Disk <= q.Disk &&
		add.CPU <= q.CPU-used.CPU && add.Memory <= q.Memory-used.Memory && add.Disk <= q.Disk-used.Disk
}

func (s *Service) ApproveVMTemplates(ctx context.Context, actor auth.User, user string, input Approval) (string, error) {
	if !actor.Can("vms.create") || !actor.Can(auth.ManageRolesPermission) {
		return "", ErrVMApproval
	}
	if !agent.ValidID(user) || len(input.Templates) > 64 || input.Templates == nil ||
		(input.Revision != "" && !agent.ValidID(input.Revision)) || input.Quota.CPU > 1<<20 || input.Quota.Memory > 1<<40 || input.Quota.Disk > 1<<40 {
		return "", ErrInvalid
	}
	var revision string
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var active bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM users WHERE id=$1 AND organization_id=$2 AND disabled_at IS NULL)", user, actor.OrganizationID).Scan(&active); err != nil {
			return err
		}
		if !active {
			return ErrNotFound
		}
		seen := map[string]bool{}
		for _, t := range input.Templates {
			if !agent.ValidID(t.ID) || !agent.ValidID(t.Host) || seen[t.ID] || !t.Image.Valid() || !input.Quota.fits(VMQuota{}, t.VMQuota) ||
				(t.VLAN != 0 && t.Generation == "") || !t.request(t.Title).Valid(t.ID) {
				return ErrInvalid
			}
			seen[t.ID] = true
			if err := requireHost(ctx, tx, actor.OrganizationID, t.Host); err != nil {
				return err
			}
			if err := CheckExternalISOVisible(ctx, tx, actor.OrganizationID, t.Host, t.Image); err != nil {
				return err
			}
		}
		var err error
		if input.Revision == "" {
			err = tx.QueryRow(ctx, `INSERT INTO self_service_profiles(organization_id,user_id,quota,templates,approved_by)
 VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING RETURNING revision::text`, actor.OrganizationID, user, input.Quota, input.Templates, actor.ID).Scan(&revision)
		} else {
			err = tx.QueryRow(ctx, `UPDATE self_service_profiles SET quota=$3,templates=$4,approved_by=$5,revision=gen_random_uuid()
 WHERE organization_id=$1 AND user_id=$2 AND revision=$6 RETURNING revision::text`, actor.OrganizationID, user, input.Quota, input.Templates, actor.ID, input.Revision).Scan(&revision)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs(organization_id,actor_id,subject_id,action,result) VALUES($1,$2,$3,'self_service.approve','applied')`, actor.OrganizationID, actor.ID, user)
		return err
	})
	return revision, err
}

// A failed start may leave a provisioned VM. Keep its reservation until
// disk disposal. Release only known first-attempt preflight rejections,
// since a previous attempt could have committed before losing its reply.
const activeVMs = ` FROM self_service_vms v JOIN jobs j ON j.id=v.job_id
 WHERE v.organization_id=$1 AND v.user_id=$2 AND NOT EXISTS(
 SELECT FROM jobs d WHERE d.organization_id=v.organization_id AND d.kind='vm.delete'
 AND d.status='completed' AND d.request->>'vmId'=v.job_id::text AND d.request->>'diskPolicy'='delete'
 AND d.created_at>j.created_at)`

func readProfile(ctx context.Context, tx pgx.Tx, org, user string, write bool) (SelfServiceProfile, error) {
	p := SelfServiceProfile{Approval: Approval{Templates: []ApprovedVM{}}, VMs: []SelfServiceVM{}}
	query := "SELECT revision::text,quota,templates FROM self_service_profiles WHERE organization_id=$1 AND user_id=$2"
	if write {
		query += " FOR UPDATE"
	} else {
		query += " FOR SHARE"
	}
	err := tx.QueryRow(ctx, query, org, user).Scan(&p.Revision, &p.Quota, &p.Templates)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	rows, err := tx.Query(ctx, "SELECT v.job_id::text,v.vm_name,j.status,v.cpu,v.memory_mib,v.disk_gib,"+
		`(j.status='failed' AND j.attempts=1 AND j.error_code IN
        ('vm_iso_missing','vm_iso_changed','vm_network_missing','port_group_plan_changed'))`+activeVMs+" ORDER BY j.created_at DESC", org, user)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var item SelfServiceVM
		var size VMQuota
		var rejected bool
		if err = rows.Scan(&item.ID, &item.Name, &item.Status, &size.CPU, &size.Memory, &size.Disk, &rejected); err != nil {
			return p, err
		}
		p.VMs = append(p.VMs, item)
		if rejected {
			continue
		}
		p.Used.CPU += size.CPU
		p.Used.Memory += size.Memory
		p.Used.Disk += size.Disk
	}
	return p, rows.Err()
}
func (s *Service) SelfService(ctx context.Context, actor auth.User, user string) (SelfServiceProfile, error) {
	if !agent.ValidID(user) {
		return SelfServiceProfile{}, ErrInvalid
	}
	if user != actor.ID && (!actor.Can(auth.ManageRolesPermission) || !actor.Can("vms.create")) {
		return SelfServiceProfile{}, ErrVMApproval
	}
	var p SelfServiceProfile
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		p, err = readProfile(ctx, tx, actor.OrganizationID, user, false)
		return err
	})
	return p, err
}
func (s *Service) OrderVM(ctx context.Context, actor auth.User, r SelfServiceRequest) (SelfServiceVM, error) {
	r.Name = strings.TrimSpace(r.Name)
	if !agent.ValidID(r.ID) || !agent.ValidID(r.Template) || !agent.ValidID(r.Revision) || r.Name == "" {
		return SelfServiceVM{}, ErrInvalid
	}
	var result SelfServiceVM
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		p, err := readProfile(ctx, tx, actor.OrganizationID, actor.ID, true)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT j.id::text,v.vm_name,j.status FROM self_service_vms v JOIN jobs j ON j.id=v.job_id
 WHERE v.organization_id=$1 AND v.user_id=$2 AND v.job_id=$3 AND v.profile_revision=$4 AND v.template_id=$5 AND v.vm_name=$6`,
			actor.OrganizationID, actor.ID, r.ID, r.Revision, r.Template, r.Name).Scan(&result.ID, &result.Name, &result.Status)
		if err == nil {
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if r.Revision != p.Revision {
			return ErrVMApproval
		}
		for _, t := range p.Templates {
			if t.ID != r.Template {
				continue
			}
			if !p.Quota.fits(p.Used, t.VMQuota) {
				return ErrVMQuota
			}
			var job Job
			if err = submitVMInTx(ctx, tx, actor, t.Host, r.ID, t.request(r.Name), &job); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `INSERT INTO self_service_vms(job_id,organization_id,user_id,profile_revision,template_id,vm_name,cpu,memory_mib,disk_gib)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING`, r.ID, actor.OrganizationID, actor.ID, r.Revision, t.ID, r.Name, t.CPU, t.Memory, t.Disk)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrConflict
			}
			result = SelfServiceVM{ID: job.ID, Name: r.Name, Status: job.Status}
			return nil
		}
		return ErrVMApproval
	})
	return result, err
}
