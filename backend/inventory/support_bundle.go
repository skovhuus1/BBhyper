package inventory

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/agent"
	"virtualization-platform/compute-engine"
)

const (
	supportMaxResources = 500
	supportMaxEvents    = 1000
)

type supportHost struct {
	ID            string    `json:"id"`
	Version       string    `json:"version,omitempty"`
	KernelVersion string    `json:"kernelVersion,omitempty"`
	Status        string    `json:"status"`
	LastContact   time.Time `json:"lastContact"`
	Role          string    `json:"role"`
	LastBootID    string    `json:"lastBootId,omitempty"`
	KVM           bool      `json:"kvm"`
	QEMU          bool      `json:"qemu"`
	QEMUVersion   string    `json:"qemuVersion,omitempty"`
	BootUpdates   bool      `json:"bootUpdates"`
}

type supportResource struct {
	ID            string    `json:"id"`
	VMID          string    `json:"vmId,omitempty"`
	Kind          string    `json:"kind"`
	ObservedAt    time.Time `json:"observedAt"`
	Stale         bool      `json:"stale"`
	State         string    `json:"state"`
	CPUCapacity   *float64  `json:"cpuCapacity,omitempty"`
	MemoryBytes   *int64    `json:"memoryBytes,omitempty"`
	DiskBytes     *int64    `json:"diskBytes,omitempty"`
	VLAN          uint16    `json:"vlan,omitempty"`
	GuestFirmware string    `json:"guestFirmware,omitempty"`
	SecureBoot    bool      `json:"secureBoot,omitempty"`
	TPM           bool      `json:"tpm,omitempty"`
	GuestAgent    bool      `json:"guestAgent,omitempty"`
	AutoStart     bool      `json:"autoStart,omitempty"`
	StartDelay    uint16    `json:"startDelaySeconds,omitempty"`
}

type supportEvent struct {
	JobID      string    `json:"jobId"`
	VMID       string    `json:"vmId,omitempty"`
	Kind       string    `json:"kind"`
	Status     string    `json:"status"`
	Code       string    `json:"code,omitempty"`
	OccurredAt time.Time `json:"occurredAt"`
}

type supportManifest struct {
	Schema             int       `json:"schema"`
	GeneratedAt        time.Time `json:"generatedAt"`
	TimelineFrom       time.Time `json:"timelineFrom"`
	ResourceLimit      int       `json:"resourceLimit"`
	EventLimit         int       `json:"eventLimit"`
	ResourcesTruncated bool      `json:"resourcesTruncated"`
	EventsTruncated    bool      `json:"eventsTruncated"`
}

var supportVersion = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}(-(dev|beta|rc)\.[0-9]{1,8})?$`)
var supportKernel = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}`)

func supportEnum(value string, choices ...string) string {
	if slices.Contains(choices, value) {
		return value
	}
	return "unknown"
}

func supportUUID(value string) string {
	if agent.ValidID(value) {
		return value
	}
	return ""
}

func supportRelease(value string) string {
	if supportVersion.MatchString(value) {
		return value
	}
	return ""
}

func supportJobKind(value string) string {
	return supportEnum(value, "host.restart", "vm.create", "vm.create-with-media", "vm.power", "vm.edit",
		"vm.delete", "vm.disk.resize", "vm.disk.limits", "vm.storage.move", "vm.filesystem.snapshot",
		"vm.filesystem.restore", "vm.finish-installation", "vm.export", "vm.import",
		"container.change", "network.portgroup.create", "network.portgroup.remove", "network.portgroup.rename",
		"network.vxlan.change", "cluster.quorum.membership",
		"cluster.quorum.provision", "update.download", "update.deliver", "update.plan", "update.prepare", "update.boot",
		"backup.create", "backup.copy", "backup.verify", "backup.restore", "backup.restore-disk", "backup.check", "backup.retention",
		"storage.zfs.dataset.change", "storage.zfs.scrub", "storage.zfs.pool.create", "storage.multipath.path",
		"storage.local.change", "network.uplink.change", "network.portgroup.create-shared",
		"vm.storage.replicate", "vm.storage.replicate-peer", "vm.replica.check", "vm.replica.network-check", "backup.prepare-files",
		"iso.download", "iso.delete")
}

func supportEventCode(value string) string {
	switch value {
	case "host_unreachable", "host_not_found", "host_identity", "host_restart_workloads_active",
		"host_restart_update_pending", "host_restart_backup_active", "host_restart_interrupted",
		"vm_start_failed", "vm_power_state", "vm_power_conflict", "vm_edit_active",
		"vm_revision_changed", "vm_network_missing", "vm_network_adapter_missing", "vm_network_unavailable", "vm_iso_missing",
		"vm_disk_capacity", "vm_disk_resize_unsupported", "vm_disk_resize_external_bitmap", "vm_disk_resize_external_bitmap_pending", "vm_start_dependency_cycle",
		"vm_start_dependency_unavailable", "vm_shutdown_timeout", "vm_shutdown_protected",
		"vm_nested_kvm_unavailable", "vm_nested_cpu_unavailable", "vm_nested_module_disabled",
		"vm_memory_target_pending", "vm_memory_target_unconfirmed",
		"backup_create_unavailable", "backup_verify_timeout", "backup_restore_timeout",
		"update_boot_interrupted", "update_delivery_interrupted", "update_plan_interrupted",
		"invalid_local_datastore_change", "local_datastore_unconfirmed", "local_datastore_disk_changed",
		"local_datastore_link_pending", "local_datastore_format_review", "local_datastore_in_use", "local_datastore_conflict", "local_datastore_unsupported",
		"invalid_zfs_pool_create", "zfs_pool_disk_changed", "zfs_pool_name_in_use", "zfs_pool_create_conflict",
		"zfs_pool_create_unsupported", "zfs_pool_create_unconfirmed", "zfs_scrub_unconfirmed", "zfs_scrub_data_errors",
		"invalid_vm_export", "invalid_vm_storage_move", "iso_delete_unconfirmed", "backup_retention_failed",
		"host_busy", "host_unavailable", "vm_delete_unknown", "vm_result_unknown", "vm_storage_move_unknown",
		"iso_transfer_interrupted", "iso_disk_space", "iso_checksum", "compute_unavailable":
		return value
	default:
		return ""
	}
}

// HostSupportBundle exports a projection of the management inventory and job
// timeline. Free text and credential-bearing records are never copied.
func (s *Service) HostSupportBundle(ctx context.Context, organization, hostID string) ([]byte, error) {
	if !agent.ValidID(hostID) {
		return nil, ErrInput
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var host supportHost
	var caps agent.Capabilities
	err = tx.QueryRow(ctx, `SELECT id::text, version, kernel, status, last_contact, capabilities
		FROM host_connections WHERE id=$1 AND organization_id=$2`, hostID, organization).
		Scan(&host.ID, &host.Version, &host.KernelVersion, &host.Status, &host.LastContact, &caps)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	host.Version = supportRelease(host.Version)
	host.KernelVersion = supportKernel.FindString(host.KernelVersion)
	host.Status = supportEnum(host.Status, "reachable", "unreachable")
	host.LastContact = host.LastContact.UTC()
	host.Role = supportEnum(caps.InstallationRole, "all-in-one", "compute", "backup", "quorum")
	host.LastBootID = supportUUID(caps.HostRestartBootID)
	host.KVM, host.QEMU, host.QEMUVersion = caps.KVMDevice, caps.QEMU.Available, supportRelease(caps.QEMU.Version)
	host.BootUpdates = caps.BootUpdates

	manifest := supportManifest{Schema: 1, GeneratedAt: time.Now().UTC(),
		ResourceLimit: supportMaxResources, EventLimit: supportMaxEvents}
	manifest.TimelineFrom = manifest.GeneratedAt.Add(-24 * time.Hour)
	resources, truncated, err := supportResources(ctx, tx, host)
	if err != nil {
		return nil, err
	}
	manifest.ResourcesTruncated = truncated
	events, eventLimit, err := supportTimeline(ctx, tx, organization, hostID, manifest.TimelineFrom)
	if err != nil {
		return nil, err
	}
	manifest.EventsTruncated = eventLimit
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return archiveSupportBundle(manifest, host, resources, events)
}

func supportResources(ctx context.Context, tx pgx.Tx, host supportHost) ([]supportResource, bool, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, kind, CASE WHEN kind='vm' THEN external_id ELSE '' END,
		observed_at, observation_valid, observed_state
		FROM host_resources WHERE host_id=$1 AND present
		ORDER BY CASE WHEN kind='host' THEN 0 WHEN kind='vm' THEN 1 ELSE 2 END, id LIMIT $2`, host.ID, supportMaxResources+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	resources := make([]supportResource, 0)
	for rows.Next() {
		if len(resources) == supportMaxResources {
			return resources, true, nil
		}
		var resource supportResource
		var valid bool
		var observed agent.Resource
		if err := rows.Scan(&resource.ID, &resource.Kind, &resource.VMID, &resource.ObservedAt, &valid, &observed); err != nil {
			return nil, false, err
		}
		resource.VMID = supportUUID(resource.VMID)
		resource.ObservedAt = resource.ObservedAt.UTC()
		resource.Stale = host.Status != "reachable" || !valid
		resource.State = supportEnum(observed.Status, "online", "offline", "running", "stopped", "suspended",
			"paused", "crashed", "failed", "available", "unavailable", "starting", "installing")
		resource.CPUCapacity = observed.CPUCapacity
		resource.MemoryBytes = observed.TotalMemory
		resource.DiskBytes = observed.TotalDisk
		if resource.Kind == "vm" {
			resource.VLAN = observed.NetworkVLAN
			resource.GuestFirmware = "bios"
			if observed.GuestFirmware.Mode == compute.FirmwareUEFI {
				resource.GuestFirmware = "uefi"
			}
			resource.SecureBoot, resource.TPM = observed.GuestFirmware.SecureBoot, observed.GuestFirmware.TPM2
			resource.GuestAgent = observed.GuestAgentEnabled
			resource.AutoStart, resource.StartDelay = observed.StartPolicy.Autostart, observed.StartPolicy.DelaySeconds
		}
		resources = append(resources, resource)
	}
	return resources, false, rows.Err()
}

func supportTimeline(ctx context.Context, tx pgx.Tx, organization, host string, since time.Time) ([]supportEvent, bool, error) {
	rows, err := tx.Query(ctx, `SELECT j.id::text,
		CASE WHEN j.kind IN ('vm.create','vm.create-with-media') THEN j.id::text ELSE COALESCE(j.request->>'vmId', '') END,
		j.kind, e.status, e.detail, e.occurred_at
		FROM jobs j JOIN job_events e ON e.job_id=j.id
		WHERE j.organization_id=$1 AND j.host_id=$2 AND e.occurred_at >= $3
		ORDER BY e.occurred_at DESC, e.sequence DESC LIMIT $4`, organization, host, since, supportMaxEvents+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	events := make([]supportEvent, 0)
	for rows.Next() {
		if len(events) == supportMaxEvents {
			return events, true, nil
		}
		var event supportEvent
		if err := rows.Scan(&event.JobID, &event.VMID, &event.Kind, &event.Status, &event.Code, &event.OccurredAt); err != nil {
			return nil, false, err
		}
		event.VMID = supportUUID(event.VMID)
		event.Kind = supportJobKind(event.Kind)
		event.Status = supportEnum(event.Status, "queued", "running", "retrying", "completed",
			"failed", "canceled", "recovery_required")
		event.Code = supportEventCode(event.Code)
		event.OccurredAt = event.OccurredAt.UTC()
		events = append(events, event)
	}
	return events, false, rows.Err()
}

func archiveSupportBundle(manifest supportManifest, host supportHost, resources []supportResource, events []supportEvent) ([]byte, error) {
	var output bytes.Buffer
	writer := zip.NewWriter(&output)
	for _, file := range []struct {
		name string
		body any
	}{
		{"manifest.json", manifest}, {"host.json", host}, {"resources.json", resources}, {"timeline.json", events},
	} {
		entry, err := writer.Create(file.name)
		if err != nil {
			return nil, err
		}
		encoder := json.NewEncoder(entry)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(file.body); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}
