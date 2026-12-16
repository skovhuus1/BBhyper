CREATE TABLE cluster_rollouts (
 id uuid PRIMARY KEY,
 organization_id uuid NOT NULL REFERENCES organizations(id),
 cluster_id uuid NOT NULL REFERENCES host_clusters(id) ON DELETE CASCADE,
 actor_id uuid NOT NULL REFERENCES users(id),
 steps jsonb NOT NULL CHECK (jsonb_typeof(steps)='array' AND jsonb_array_length(steps) BETWEEN 2 AND 128),
 position_index integer NOT NULL DEFAULT 0 CHECK(position_index>=0 AND position_index<=jsonb_array_length(steps)),
 state text NOT NULL DEFAULT 'running' CHECK(state IN ('running','paused','failed','completed','canceled')),
 reason text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 checked_at timestamptz NOT NULL DEFAULT now(),
 changed_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX one_active_rollout_per_cluster ON cluster_rollouts(cluster_id) WHERE state IN ('running','paused');
CREATE INDEX cluster_rollout_due ON cluster_rollouts(checked_at) WHERE state='running';
