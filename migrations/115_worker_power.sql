ALTER TABLE host_connections ADD COLUMN quorum_observation text NOT NULL DEFAULT '';
CREATE TABLE worker_power (
 cluster_id uuid PRIMARY KEY REFERENCES host_clusters ON DELETE RESTRICT,
 host_id uuid NOT NULL UNIQUE REFERENCES host_connections ON DELETE RESTRICT,
 agent_id uuid NOT NULL, requested_at timestamptz NOT NULL DEFAULT now(),
 checked_at timestamptz NOT NULL DEFAULT '-infinity',
 state text NOT NULL DEFAULT 'requested'
);
-- A reservation is durable before dispatch and survives policy removal.
CREATE FUNCTION reserve_idle_worker() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.standby IS NOT NULL AND NEW.standby IS DISTINCT FROM OLD.standby THEN
  INSERT INTO worker_power(cluster_id,host_id,agent_id)
  SELECT NEW.cluster_id,id,agent_id FROM host_connections WHERE id=NEW.standby AND cluster_id=NEW.cluster_id;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER reserve_idle_worker AFTER UPDATE OF standby ON cluster_policy FOR EACH ROW EXECUTE FUNCTION reserve_idle_worker();
