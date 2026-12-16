-- Existing scoped assignments only conveyed inventory visibility. An
-- administrator must explicitly enable control, even on an operator grant.
ALTER TABLE role_assignments ADD COLUMN scope_vm_power boolean NOT NULL DEFAULT false,
 ADD CONSTRAINT scope_vm_power_role CHECK (NOT scope_vm_power OR
  (role_id='infrastructure-operator' AND scope_kind IN ('datacenter','cluster','host','vm')));

CREATE VIEW scoped_vm_power AS
 SELECT DISTINCT s.org,a.user_id,s.id AS resource_id,s.host AS host_id,r.external_id AS vm_id
 FROM inventory_scopes s
 JOIN host_resources r ON r.id=s.id AND s.kind='vm' AND r.host_id=s.host
 JOIN users u ON u.organization_id=s.org AND u.disabled_at IS NULL
 JOIN role_assignments a ON a.user_id=u.id AND a.scope_vm_power
 JOIN role_permissions p ON p.role_id=a.role_id AND p.permission_id='vms.power'
 WHERE (a.scope_kind='datacenter' AND a.scope_id=s.dc)
 OR (a.scope_kind='cluster' AND a.scope_id=s.cluster)
 OR (a.scope_kind='host' AND a.scope_id=s.host)
 OR (a.scope_kind='vm' AND a.scope_id=s.id);
