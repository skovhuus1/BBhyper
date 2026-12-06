ALTER TABLE jobs DROP CONSTRAINT jobs_host_scope;
ALTER TABLE jobs ADD CONSTRAINT jobs_host_scope CHECK (
    (host_id IS NULL) = (kind IN ('update.download','update.cluster'))
);

CREATE UNIQUE INDEX jobs_active_rolling_update ON jobs (organization_id, (request #>> '{approval,clusterId}'))
    WHERE kind='update.cluster' AND status IN ('queued','running','retrying');
