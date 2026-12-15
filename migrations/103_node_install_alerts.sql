ALTER TABLE alerts DROP CONSTRAINT alerts_host_scope;
ALTER TABLE alerts ADD CONSTRAINT alerts_host_scope CHECK (
    host_id IS NOT NULL OR kind IN ('job.failed','update.available','node.install-failed','node.install-unconfirmed')
);

-- Before enrollment there is no host connection. Group retries by system within
-- the organization, without copying Redfish paths, credentials or diagnostics.
CREATE FUNCTION observe_installer_launch() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    incident text;
BEGIN
    IF TG_OP='UPDATE' AND NEW.status=OLD.status THEN
        RETURN NEW;
    END IF;
    IF NEW.status NOT IN ('started','closed','failed','needs_check') THEN
        RETURN NEW;
    END IF;
    incident := CASE NEW.status
        WHEN 'failed' THEN 'node.install-failed'
        WHEN 'needs_check' THEN 'node.install-unconfirmed'
        ELSE '' END;
    UPDATE alerts SET resolved_at=clock_timestamp()
        WHERE organization_id=NEW.organization_id AND subject_id=NEW.system_uuid
        AND kind IN ('node.install-failed','node.install-unconfirmed')
        AND kind<>incident AND resolved_at IS NULL;
    IF incident<>'' THEN
        PERFORM record_alert(NEW.organization_id,NULL,NEW.system_uuid,incident,
            CASE WHEN NEW.status='failed' THEN 'critical' ELSE 'warning' END,
            'BMC '||NEW.system_uuid::text);
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER bmc_installer_launch_alert
AFTER INSERT OR UPDATE OF status ON bmc_installer_launches
FOR EACH ROW EXECUTE FUNCTION observe_installer_launch();
