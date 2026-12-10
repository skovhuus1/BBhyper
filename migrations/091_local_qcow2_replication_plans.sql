ALTER TABLE local_replication_plans
    ADD COLUMN destination_store_id uuid,
    ALTER COLUMN destination_pool_guid DROP NOT NULL,
    ADD CONSTRAINT local_replication_plans_one_destination
        CHECK (num_nonnulls(destination_pool_guid, destination_store_id) = 1),
    ADD UNIQUE (organization_id,host_id,vm_id,destination_store_id);
