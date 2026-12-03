CREATE UNIQUE INDEX jobs_active_zfs_scrub ON jobs (host_id, (request->>'poolGuid'))
    WHERE kind='storage.zfs.scrub' AND status IN ('queued','running','retrying','recovery_required');
