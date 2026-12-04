ALTER TABLE ha_failover_events
    ADD COLUMN guest_check text CHECK (guest_check IN ('responsive','timed_out','interrupted')),
    ADD COLUMN guest_checked_at timestamptz,
    ADD CHECK ((guest_check IS NULL) = (guest_checked_at IS NULL)),
    ADD CHECK (guest_checked_at >= confirmed_at);
