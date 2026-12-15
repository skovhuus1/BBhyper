-- Historical reboots predate cluster reservations and need no acknowledgement.
ALTER TABLE jobs ADD COLUMN cluster_reboot_pending boolean NOT NULL DEFAULT false;
CREATE INDEX jobs_pending_cluster_reboot ON jobs(host_id) WHERE cluster_reboot_pending;
