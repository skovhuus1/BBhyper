INSERT INTO permissions (id) VALUES ('vms.recovery.exercise');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'vms.recovery.exercise'),
    ('datacenter-admin', 'vms.recovery.exercise');

CREATE UNIQUE INDEX jobs_replica_check_active_host ON jobs (host_id)
    WHERE kind='vm.replica.check' AND status IN ('queued','running','retrying','recovery_required');

CREATE INDEX jobs_replica_check_history ON jobs (organization_id, (request->>'pointId'), created_at DESC, id DESC)
    WHERE kind='vm.replica.check';
