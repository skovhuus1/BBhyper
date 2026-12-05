ALTER TABLE bmc_installer_launches
    ADD COLUMN registration_slot text NOT NULL DEFAULT '' CHECK (length(registration_slot)<=512 AND
        (registration_slot='' OR registration_slot<>slot_path)),
    ADD COLUMN registration_hash text NOT NULL DEFAULT '',
    ADD CONSTRAINT bmc_registration_approval CHECK ((registration_slot='')=(registration_hash='') AND
        (registration_hash='' OR registration_hash ~ '^[0-9a-f]{64}$'));

ALTER TABLE managed_node_joins
    ADD COLUMN registration_media bytea,
    ADD CONSTRAINT managed_join_registration_media CHECK (registration_media IS NULL OR delivery_payload IS NOT NULL);
