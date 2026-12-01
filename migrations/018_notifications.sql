INSERT INTO permissions (id) VALUES ('notifications.read'), ('notifications.ack'), ('notifications.manage');
INSERT INTO role_permissions (role_id, permission_id) VALUES
    ('super-admin', 'notifications.read'), ('super-admin', 'notifications.ack'), ('super-admin', 'notifications.manage'),
    ('infrastructure-operator', 'notifications.read'), ('infrastructure-operator', 'notifications.ack');

CREATE TABLE alerts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    host_id uuid NOT NULL,
    subject_id uuid NOT NULL,
    kind text NOT NULL,
    severity text NOT NULL CHECK (severity IN ('info','warning','critical')),
    source_name text NOT NULL,
    first_seen timestamptz NOT NULL DEFAULT clock_timestamp(),
    last_seen timestamptz NOT NULL DEFAULT clock_timestamp(),
    observations bigint NOT NULL DEFAULT 1 CHECK (observations > 0),
    acknowledged_at timestamptz,
    acknowledged_by uuid REFERENCES users (id) ON DELETE SET NULL,
    resolved_at timestamptz,
    UNIQUE (organization_id,id)
);
CREATE UNIQUE INDEX alerts_active_source ON alerts (organization_id,kind,subject_id) WHERE resolved_at IS NULL;
CREATE INDEX alerts_source_history ON alerts (organization_id,kind,subject_id,first_seen DESC);
CREATE INDEX alerts_recent ON alerts (organization_id,first_seen DESC,id DESC);

CREATE TABLE notification_channels (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    kind text NOT NULL CHECK (kind IN ('smtp','webhook','teams','slack','discord')),
    name text NOT NULL,
    settings bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    disabled_at timestamptz,
    UNIQUE (organization_id,id)
);
CREATE UNIQUE INDEX notification_channels_name ON notification_channels (organization_id,lower(name)) WHERE disabled_at IS NULL;

CREATE TABLE notification_maintenance (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    host_id uuid,
    reason text NOT NULL,
    starts_at timestamptz NOT NULL,
    ends_at timestamptz NOT NULL CHECK (ends_at > starts_at),
    cancelled_at timestamptz,
    FOREIGN KEY (host_id,organization_id) REFERENCES host_connections (id,organization_id) ON DELETE CASCADE
);
CREATE INDEX notification_maintenance_schedule ON notification_maintenance (organization_id,ends_at) WHERE cancelled_at IS NULL;

CREATE TABLE notification_deliveries (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL,
    alert_id uuid NOT NULL,
    channel_id uuid NOT NULL,
    status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','retrying','delivered','failed','skipped')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 5),
    available_at timestamptz NOT NULL DEFAULT now(),
    attempted_at timestamptz,
    finished_at timestamptz,
    lease_id uuid,
    lease_until timestamptz,
    FOREIGN KEY (organization_id,alert_id) REFERENCES alerts (organization_id,id) ON DELETE CASCADE,
    FOREIGN KEY (organization_id,channel_id) REFERENCES notification_channels (organization_id,id),
    UNIQUE (alert_id,channel_id),
    CHECK ((status = 'running') = (lease_id IS NOT NULL AND lease_until IS NOT NULL))
);
CREATE INDEX notification_deliveries_due ON notification_deliveries (available_at,id) WHERE status IN ('queued','retrying','running');

CREATE FUNCTION record_alert(org uuid, host uuid, subject uuid, alert_kind text, level text, source text) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    alert_id uuid;
BEGIN
    INSERT INTO alerts (organization_id,host_id,subject_id,kind,severity,source_name)
    VALUES (org,host,subject,alert_kind,level,source)
    ON CONFLICT (organization_id,kind,subject_id) WHERE resolved_at IS NULL DO UPDATE
        SET last_seen=clock_timestamp(),observations=alerts.observations+1,
            severity=EXCLUDED.severity,source_name=EXCLUDED.source_name
    RETURNING id INTO alert_id;
    INSERT INTO notification_deliveries (organization_id,alert_id,channel_id)
        SELECT org,alert_id,id FROM notification_channels WHERE organization_id=org AND disabled_at IS NULL
        ON CONFLICT ON CONSTRAINT notification_deliveries_alert_id_channel_id_key DO NOTHING;
END;
$$;

CREATE FUNCTION record_host_alert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        UPDATE alerts SET resolved_at=clock_timestamp()
            WHERE organization_id=OLD.organization_id AND kind='host.unreachable' AND subject_id=OLD.id AND resolved_at IS NULL;
    ELSIF NEW.status='unreachable' THEN
        PERFORM record_alert(NEW.organization_id,NEW.id,NEW.id,'host.unreachable','critical',NEW.name);
    ELSIF TG_OP='UPDATE' AND OLD.status='unreachable' THEN
        UPDATE alerts SET resolved_at=clock_timestamp()
            WHERE organization_id=NEW.organization_id AND kind='host.unreachable' AND subject_id=NEW.id AND resolved_at IS NULL;
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER bbhyper_host_alert AFTER INSERT OR UPDATE OF status OR DELETE ON host_connections
    FOR EACH ROW EXECUTE FUNCTION record_host_alert();

CREATE FUNCTION record_job_alert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        UPDATE alerts SET resolved_at=clock_timestamp()
            WHERE organization_id=OLD.organization_id AND kind='job.failed' AND subject_id=OLD.id AND resolved_at IS NULL;
    ELSIF NEW.status IN ('failed','recovery_required') AND (TG_OP='INSERT' OR OLD.status<>NEW.status) THEN
        PERFORM record_alert(NEW.organization_id,NEW.host_id,NEW.id,'job.failed',
            CASE WHEN NEW.status='recovery_required' THEN 'critical' ELSE 'warning' END,NEW.kind);
    ELSIF NEW.status NOT IN ('failed','recovery_required') AND TG_OP='UPDATE'
        AND OLD.status IN ('failed','recovery_required') THEN
        UPDATE alerts SET resolved_at=clock_timestamp()
            WHERE organization_id=NEW.organization_id AND kind='job.failed' AND subject_id=NEW.id AND resolved_at IS NULL;
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER bbhyper_job_alert AFTER INSERT OR UPDATE OF status OR DELETE ON jobs
    FOR EACH ROW EXECUTE FUNCTION record_job_alert();

INSERT INTO alerts (organization_id,host_id,subject_id,kind,severity,source_name,first_seen,last_seen)
SELECT organization_id,id,id,'host.unreachable','critical',name,last_attempt,last_attempt
FROM host_connections WHERE status='unreachable';
INSERT INTO alerts (organization_id,host_id,subject_id,kind,severity,source_name,first_seen,last_seen)
SELECT organization_id,host_id,id,'job.failed',
    CASE WHEN status='recovery_required' THEN 'critical' ELSE 'warning' END,
    kind,COALESCE(finished_at,created_at),COALESCE(finished_at,created_at)
FROM jobs WHERE status IN ('failed','recovery_required');
