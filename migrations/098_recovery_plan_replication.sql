ALTER TABLE peer_replication_plans
    ADD COLUMN recovery_plan_id uuid,
    ADD COLUMN recovery_rpo_seconds bigint,
    ADD CONSTRAINT peer_replication_recovery_plan
        FOREIGN KEY (recovery_plan_id, organization_id) REFERENCES recovery_plans(id, organization_id),
    ADD CONSTRAINT peer_replication_recovery_rpo
        CHECK ((recovery_plan_id IS NULL AND recovery_rpo_seconds IS NULL)
            OR (recovery_plan_id IS NOT NULL AND recovery_rpo_seconds IS NOT NULL
                AND recovery_rpo_seconds BETWEEN 1 AND 9223372036));

CREATE INDEX peer_replication_recovery_owner
    ON peer_replication_plans (organization_id, recovery_plan_id)
    WHERE recovery_plan_id IS NOT NULL;
