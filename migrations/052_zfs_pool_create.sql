CREATE UNIQUE INDEX jobs_active_zfs_pool_create ON jobs (host_id)
    WHERE kind='storage.zfs.pool.create' AND status IN ('queued','running','retrying','recovery_required');
