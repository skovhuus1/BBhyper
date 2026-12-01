ALTER TABLE host_connections ADD COLUMN boot_update jsonb;
ALTER TABLE host_connections ADD COLUMN boot_update_seen_at timestamptz;
