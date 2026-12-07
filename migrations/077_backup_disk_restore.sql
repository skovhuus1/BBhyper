CREATE INDEX jobs_backup_disk_restore_history ON jobs
    (organization_id,host_id,(request->>'repositoryId'),(request->>'pointId'),created_at DESC,id)
    WHERE kind='backup.restore-disk';
