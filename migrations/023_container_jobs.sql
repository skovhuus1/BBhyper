INSERT INTO permissions (id) VALUES ('containers.manage'), ('containers.privileged');
INSERT INTO role_permissions (role_id,permission_id) VALUES
    ('super-admin','containers.manage'), ('super-admin','containers.privileged'),
    ('infrastructure-operator','containers.manage');

ALTER TABLE jobs ADD COLUMN container_attempt integer NOT NULL DEFAULT 1 CHECK (container_attempt > 0);
ALTER TABLE jobs DROP CONSTRAINT jobs_phase_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_phase_check CHECK (phase IN
    ('','downloading','creating','ubuntu_ready','ubuntu_installing','ubuntu_booting',
     'vxlan_peer','vxlan_rollback','vxlan_verify','container_on_host'));

CREATE TABLE container_job_reservations (
    agent_id uuid NOT NULL,
    container_id uuid NOT NULL,
    job_id uuid NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
    PRIMARY KEY (agent_id, container_id)
);
CREATE INDEX container_job_reservations_job ON container_job_reservations (job_id);
