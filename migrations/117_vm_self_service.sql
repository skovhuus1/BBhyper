CREATE TABLE self_service_profiles (
 organization_id uuid NOT NULL REFERENCES organizations ON DELETE CASCADE,
 user_id uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
 revision uuid NOT NULL DEFAULT gen_random_uuid(),
 quota jsonb NOT NULL,
 templates jsonb NOT NULL,
 approved_by uuid NOT NULL REFERENCES users
);
CREATE TABLE self_service_vms (
 job_id uuid PRIMARY KEY REFERENCES jobs,
 organization_id uuid NOT NULL REFERENCES organizations,
 user_id uuid NOT NULL REFERENCES users,
 profile_revision uuid NOT NULL,
 template_id uuid NOT NULL,
 vm_name text NOT NULL,
 cpu int NOT NULL CHECK(cpu>0),
 memory_mib bigint NOT NULL CHECK(memory_mib>0),
 disk_gib bigint NOT NULL CHECK(disk_gib>0)
);
CREATE INDEX self_service_by_owner ON self_service_vms(organization_id,user_id);
