CREATE UNIQUE INDEX jobs_active_host_evacuation ON jobs (host_id)
    WHERE kind='host.evacuate' AND status IN ('queued','running','retrying');
