DROP INDEX jobs_replica_check_active_host;

CREATE UNIQUE INDEX jobs_replica_check_active_host ON jobs (host_id)
    WHERE kind IN ('vm.replica.check','vm.replica.network-check')
      AND status IN ('queued','running','retrying','recovery_required');
