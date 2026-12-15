ALTER TABLE alerts DROP CONSTRAINT alerts_host_scope;
ALTER TABLE alerts ADD CONSTRAINT alerts_host_scope CHECK (host_id IS NOT NULL OR kind IN ('job.failed','update.available'));
