ALTER TABLE jobs ADD COLUMN live_migration_cancel_requested boolean NOT NULL DEFAULT false;
ALTER TABLE jobs ADD CONSTRAINT jobs_live_migration_cancel_requested_check
    CHECK (NOT live_migration_cancel_requested OR kind='vm.host.live_migrate');
