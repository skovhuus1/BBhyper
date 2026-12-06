ALTER TABLE jobs ADD COLUMN boot_health_baseline jsonb;
ALTER TABLE jobs ADD CONSTRAINT jobs_boot_health_baseline_check CHECK (
    boot_health_baseline IS NULL OR
    (kind='update.boot' AND request->>'action'='reboot' AND jsonb_typeof(boot_health_baseline)='object')
);
