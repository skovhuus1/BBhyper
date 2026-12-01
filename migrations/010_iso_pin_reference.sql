CREATE INDEX jobs_iso_pin_reference_idx ON jobs (host_id, (request#>>'{media,sha256}'))
    WHERE kind='vm.finish-installation' AND request @> '{"keepISO":true}'
      AND status IN ('queued','running','retrying','recovery_required');
