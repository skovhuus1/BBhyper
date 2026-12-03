INSERT INTO permissions (id) VALUES ('clusters.quorum.manage');
INSERT INTO role_permissions (role_id,permission_id) VALUES
    ('super-admin','clusters.quorum.manage'),
    ('cluster-admin','clusters.quorum.manage');

ALTER TABLE jobs DROP CONSTRAINT jobs_phase_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_phase_check CHECK (phase IN
    ('','downloading','creating','ubuntu_ready','ubuntu_installing','ubuntu_booting',
     'vxlan_peer','vxlan_rollback','vxlan_verify','container_on_host','vm_import_on_host','vm_export_on_host',
     'vm_import_transfer','backup_verify_on_host','backup_create_on_host','backup_restore_on_host',
     'backup_check_on_host','backup_copy_on_host','zfs_scrub_on_host','vm_storage_move_on_host',
     'vm_storage_move_paused','host_restart_waiting','quorum_membership_recovery'));

CREATE UNIQUE INDEX jobs_active_quorum_membership
    ON jobs (organization_id, (request->>'clusterId'))
    WHERE kind='cluster.quorum.membership'
      AND status IN ('queued','running','retrying','recovery_required');
