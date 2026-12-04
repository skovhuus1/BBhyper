CREATE TABLE filesystem_snapshot_plans (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL,
    host_id uuid NOT NULL,
    vm_id uuid NOT NULL,
    actor_id uuid NOT NULL REFERENCES users (id),
    revision uuid NOT NULL DEFAULT gen_random_uuid(),
    enabled boolean NOT NULL,
    cron text NOT NULL CHECK (length(cron) BETWEEN 1 AND 128),
    keep_count bigint NOT NULL CHECK (keep_count > 0),
    next_run_at timestamptz NOT NULL,
    available_at timestamptz NOT NULL DEFAULT now(),
    last_outcome text NOT NULL DEFAULT '',
    last_job_id uuid REFERENCES jobs (id) ON DELETE SET NULL,
    FOREIGN KEY (host_id,organization_id) REFERENCES host_connections (id,organization_id) ON DELETE CASCADE,
    UNIQUE (organization_id,host_id,vm_id)
);

CREATE INDEX filesystem_snapshot_plans_due
    ON filesystem_snapshot_plans (next_run_at, available_at, id) WHERE enabled;
CREATE INDEX jobs_filesystem_snapshot_history
    ON jobs (organization_id,(request->>'planId'),finished_at DESC)
    WHERE kind='vm.filesystem.snapshot' AND status='completed';

ALTER TABLE jobs DROP CONSTRAINT jobs_phase_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_phase_check CHECK (phase IN
    ('','downloading','creating','ubuntu_ready','ubuntu_installing','ubuntu_booting',
     'vxlan_peer','vxlan_rollback','vxlan_verify','container_on_host','vm_import_on_host','vm_export_on_host',
     'vm_import_transfer','backup_verify_on_host','backup_create_on_host','backup_restore_on_host',
     'backup_check_on_host','backup_copy_on_host','zfs_scrub_on_host','vm_storage_move_on_host',
     'vm_storage_move_paused','host_restart_waiting','quorum_membership_recovery','filesystem_snapshot_on_host'));

DROP INDEX jobs_active_vm_change;
CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id, (request->>'vmId'))
    WHERE (kind IN ('vm.power','vm.edit','vm.delete','vm.disk.resize','vm.disk.limits','vm.export','backup.create',
                    'vm.storage.move','vm.filesystem.snapshot')
        AND status IN ('queued','running','retrying'))
    OR (kind='vm.delete' AND status='recovery_required')
    OR (kind='vm.storage.move' AND request->>'live'='true' AND status='recovery_required');
