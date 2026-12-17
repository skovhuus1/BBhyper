CREATE TABLE cross_cluster_moves(
 id uuid PRIMARY KEY,
 organization_id uuid NOT NULL REFERENCES organizations(id),
 actor uuid NOT NULL REFERENCES users(id),
 source_host uuid NOT NULL,
 target_host uuid NOT NULL,
 vm uuid NOT NULL,
 command jsonb NOT NULL,
 state text NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','transferring','paused','completed','rejected')),
 changed_at timestamptz NOT NULL DEFAULT now(),
 CHECK(source_host<>target_host)
);
CREATE UNIQUE INDEX one_cross_cluster_move ON cross_cluster_moves(organization_id,vm)
 WHERE state NOT IN ('completed','rejected');
