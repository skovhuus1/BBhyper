ALTER TABLE jobs DROP CONSTRAINT jobs_phase_check;
ALTER TABLE jobs
    ADD CONSTRAINT jobs_phase_check CHECK (phase IN ('','downloading','creating','ubuntu_ready','ubuntu_installing','ubuntu_booting')),
    ADD COLUMN installation_deadline timestamptz;

CREATE TABLE vm_ubuntu_profiles (
    job_id uuid PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    ciphertext bytea NOT NULL
);
