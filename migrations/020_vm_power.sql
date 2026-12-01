CREATE UNIQUE INDEX jobs_active_vm_power ON jobs (host_id,(request->>'vmId'))
    WHERE kind='vm.power' AND status IN ('queued','running','retrying');

CREATE INDEX host_resources_present_vm ON host_resources (external_id,host_id) WHERE kind='vm' AND present;
