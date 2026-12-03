ALTER TABLE vm_storage_policies ADD COLUMN balancing_actor uuid REFERENCES users(id) ON DELETE SET NULL;

CREATE UNIQUE INDEX jobs_active_automatic_storage_move ON jobs (host_id)
    WHERE kind='vm.storage.move' AND (request ? 'automaticPolicyRevision')
        AND status IN ('queued','running','retrying');

CREATE INDEX jobs_automatic_storage_move_vm_revision ON jobs (host_id, (request->>'vmId'), (request->>'revision'))
    WHERE kind='vm.storage.move' AND (request ? 'automaticPolicyRevision');
