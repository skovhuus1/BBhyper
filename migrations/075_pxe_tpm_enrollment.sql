ALTER TABLE node_installer_registrations ADD COLUMN pxe_ek_sha256 text
    CHECK (pxe_ek_sha256 IS NULL OR (bmc_launch_id IS NULL AND pxe_ek_sha256 ~ '^[0-9a-f]{64}$'));

CREATE INDEX node_installer_pxe_tpm_lookup ON node_installer_registrations (pxe_ek_sha256, system_uuid, version)
    WHERE pxe_ek_sha256 IS NOT NULL;
