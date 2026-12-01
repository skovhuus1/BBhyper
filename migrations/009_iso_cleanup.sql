CREATE TABLE iso_cleanup_candidates (
    job_id uuid PRIMARY KEY REFERENCES jobs (id) ON DELETE CASCADE,
    vm_id uuid NOT NULL,
    cache_id uuid NOT NULL,
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    available_at timestamptz NOT NULL DEFAULT now(),
    disposition text NOT NULL DEFAULT 'pending'
        CHECK (disposition IN ('pending', 'removed', 'absent', 'retained'))
);

CREATE INDEX iso_cleanup_pending_idx ON iso_cleanup_candidates (available_at, job_id)
    WHERE disposition = 'pending';

CREATE INDEX host_connections_agent_idx ON host_connections (agent_id);
CREATE INDEX jobs_media_reference_idx ON jobs (host_id, (CASE WHEN kind='vm.create-with-media'
    THEN request#>>'{installation,sha256}' ELSE request->>'sha256' END))
    WHERE kind IN ('vm.create-with-media','iso.download')
      AND status IN ('queued','running','retrying','recovery_required');
