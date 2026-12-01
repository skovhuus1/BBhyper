INSERT INTO permissions (id) VALUES ('vms.delete'), ('vms.delete.disk');
INSERT INTO role_permissions (role_id,permission_id) VALUES
    ('super-admin','vms.delete'), ('super-admin','vms.delete.disk'), ('infrastructure-operator','vms.delete');

DROP INDEX jobs_active_vm_change;
CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id,(request->>'vmId'))
    WHERE (kind IN ('vm.power','vm.edit','vm.delete') AND status IN ('queued','running','retrying'))
    OR (kind='vm.delete' AND status='recovery_required');
