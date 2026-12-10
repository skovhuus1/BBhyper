CREATE TABLE recovery_exercise_hosts (
    job_id uuid NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
    host_id uuid NOT NULL,
    PRIMARY KEY (job_id, host_id)
);

CREATE INDEX recovery_exercise_hosts_by_host ON recovery_exercise_hosts(host_id, job_id);
