CREATE INDEX jobs_local_qcow2_replication_history ON jobs (organization_id,host_id,
    (request->>'vmId'),(request->>'destinationStoreId'),created_at DESC,id DESC)
    WHERE kind='vm.storage.replicate' AND status='completed' AND request ? 'destinationStoreId';
