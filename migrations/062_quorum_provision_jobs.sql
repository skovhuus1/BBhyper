CREATE TABLE quorum_provision_credentials (
    job_id uuid PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    fingerprint bytea NOT NULL CHECK (octet_length(fingerprint)=32),
    ciphertext bytea
);

DROP INDEX jobs_active_quorum_membership;
CREATE UNIQUE INDEX jobs_active_quorum_membership
    ON jobs (organization_id, (request->>'clusterId'))
    WHERE kind IN ('cluster.quorum.membership','cluster.quorum.provision')
      AND status IN ('queued','running','retrying','recovery_required');
