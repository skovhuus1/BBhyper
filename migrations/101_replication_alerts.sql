ALTER TABLE local_replication_plans ADD COLUMN monitoring_since timestamptz NOT NULL DEFAULT now();
ALTER TABLE peer_replication_plans ADD COLUMN monitoring_since timestamptz NOT NULL DEFAULT now();

CREATE FUNCTION track_replication_monitoring() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='DELETE' OR NOT NEW.enabled THEN
        UPDATE alerts SET resolved_at=clock_timestamp()
            WHERE organization_id=OLD.organization_id AND subject_id=OLD.id
                AND kind=TG_ARGV[0] AND resolved_at IS NULL;
    ELSIF NOT OLD.enabled THEN
        NEW.monitoring_since := clock_timestamp();
    END IF;
    IF TG_OP='DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER monitor_local_replication BEFORE UPDATE OF enabled OR DELETE ON local_replication_plans
    FOR EACH ROW EXECUTE FUNCTION track_replication_monitoring('replication.local-delayed');
CREATE TRIGGER monitor_peer_replication BEFORE UPDATE OF enabled OR DELETE ON peer_replication_plans
    FOR EACH ROW EXECUTE FUNCTION track_replication_monitoring('replication.peer-delayed');
