ALTER TABLE local_replication_plans
    ADD COLUMN allow_live boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT local_replication_plans_live_qcow2
        CHECK (NOT allow_live OR destination_store_id IS NOT NULL);
