ALTER TABLE backup_plans
    ADD COLUMN copy_repository_ids uuid[],
    ADD COLUMN restore_check_repository_id uuid,
    ADD CHECK (copy_repository_ids IS NULL OR (
        array_position(copy_repository_ids, NULL) IS NULL
        AND NOT repository_id = ANY(copy_repository_ids)
        AND copy_repository_id IS NOT DISTINCT FROM copy_repository_ids[1]
    )),
    ADD CHECK (restore_check_repository_id IS NULL OR (
        restore_check IS NOT NULL AND (
            restore_check_repository_id = repository_id
            OR restore_check_repository_id = ANY(COALESCE(copy_repository_ids, '{}'::uuid[]))
        )
    ));

ALTER TABLE backup_plan_runs ADD COLUMN restore_check_repository_id uuid;

CREATE TABLE backup_plan_run_copies (
    backup_job_id uuid NOT NULL REFERENCES backup_plan_runs (backup_job_id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position > 0),
    repository_id uuid NOT NULL,
    job_id uuid UNIQUE REFERENCES jobs (id),
    PRIMARY KEY (backup_job_id,position),
    UNIQUE (backup_job_id,repository_id)
);

INSERT INTO backup_plan_run_copies (backup_job_id,position,repository_id,job_id)
SELECT backup_job_id,1,copy_repository_id,copy_job_id
FROM backup_plan_runs WHERE copy_repository_id IS NOT NULL;
