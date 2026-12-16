ALTER TABLE cluster_rollouts ADD COLUMN evacuate boolean NOT NULL DEFAULT false;
CREATE TABLE cluster_rollout_moves (
 operation uuid PRIMARY KEY,
 rollout uuid NOT NULL REFERENCES cluster_rollouts(id),
 position_index integer NOT NULL CHECK(position_index>=0),
 source_host uuid NOT NULL,
 target_host uuid NOT NULL CHECK(source_host<>target_host),
 vm uuid NOT NULL,
 command jsonb NOT NULL,
 phase text NOT NULL CHECK(phase IN ('release','activate','verify','confirmed')),
 changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(rollout,position_index,vm)
);
CREATE UNIQUE INDEX one_rollout_move ON cluster_rollout_moves(rollout) WHERE phase<>'confirmed';
