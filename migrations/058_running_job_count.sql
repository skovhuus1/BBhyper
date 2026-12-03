CREATE INDEX jobs_org_running_idx ON jobs (organization_id) WHERE status = 'running';
