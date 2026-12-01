ALTER TABLE jobs DROP CONSTRAINT jobs_phase_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_phase_check CHECK (phase IN
    ('','downloading','creating','ubuntu_ready','ubuntu_installing','ubuntu_booting','vxlan_peer','vxlan_rollback'));

CREATE TABLE vxlan_endpoint_reservations (
    job_id uuid NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    host_id uuid NOT NULL REFERENCES host_connections (id),
    vlan integer NOT NULL CHECK (vlan BETWEEN 2 AND 4094),
    PRIMARY KEY (host_id,vlan)
);
CREATE INDEX vxlan_endpoint_job_idx ON vxlan_endpoint_reservations (job_id);
