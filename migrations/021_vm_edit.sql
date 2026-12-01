INSERT INTO permissions (id) VALUES ('vms.edit');
INSERT INTO role_permissions (role_id,permission_id) VALUES
    ('super-admin','vms.edit'), ('infrastructure-operator','vms.edit');

CREATE UNIQUE INDEX jobs_active_vm_change ON jobs (host_id,(request->>'vmId'))
    WHERE kind IN ('vm.power','vm.edit') AND status IN ('queued','running','retrying');
DROP INDEX jobs_active_vm_power;
