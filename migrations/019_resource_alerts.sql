CREATE FUNCTION apply_alert_observation(org uuid, node uuid, subject uuid, alert_kind text, level text, source text, active boolean)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF active IS TRUE THEN
        PERFORM record_alert(org,node,subject,alert_kind,level,source);
    ELSIF active IS FALSE THEN
        UPDATE alerts SET resolved_at=clock_timestamp()
            WHERE organization_id=org AND kind=alert_kind AND subject_id=subject AND resolved_at IS NULL;
    END IF;
END;
$$;

CREATE OR REPLACE FUNCTION record_host_alert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        UPDATE alerts SET resolved_at=clock_timestamp()
            WHERE organization_id=OLD.organization_id AND host_id=OLD.id AND resolved_at IS NULL;
    ELSIF NEW.status='unreachable' THEN
        PERFORM record_alert(NEW.organization_id,NEW.id,NEW.id,'host.unreachable','critical',NEW.name);
    ELSIF TG_OP='UPDATE' AND OLD.status='unreachable' THEN
        PERFORM apply_alert_observation(NEW.organization_id,NEW.id,NEW.id,'host.unreachable','critical',NEW.name,false);
    END IF;
    RETURN NULL;
END;
$$;

CREATE FUNCTION observed_host_cpu(resource uuid, sampled_at timestamptz) RETURNS double precision
LANGUAGE sql STABLE AS $$
    WITH current_sample AS (
        SELECT bucket,observed_at,counters
        FROM resource_metric_samples
        WHERE resource_id=resource AND bucket=date_bin(interval '30 seconds',sampled_at,timestamptz '2000-01-01 UTC')
            AND observed_at=sampled_at
    ), deltas AS (
        SELECT
            (s.counters->'cpu'->>'busy')::bigint-(p.counters->'cpu'->>'busy')::bigint AS busy,
            (s.counters->'cpu'->>'total')::bigint-(p.counters->'cpu'->>'total')::bigint AS total
        FROM current_sample s
        JOIN LATERAL (
            SELECT counters,observed_at FROM resource_metric_samples
            WHERE resource_id=resource AND bucket BETWEEN s.bucket-interval '2 minutes' AND s.bucket-interval '30 seconds'
                AND s.observed_at-observed_at BETWEEN interval '55 seconds' AND interval '90 seconds'
            ORDER BY bucket DESC LIMIT 1
        ) p ON true
        WHERE s.counters->>'generation'=p.counters->>'generation'
            AND (s.counters->>'clockMicros')::bigint-(p.counters->>'clockMicros')::bigint BETWEEN 55000000 AND 90000000
    )
    SELECT 100.0*busy::double precision/total::double precision
    FROM deltas WHERE total>0 AND busy BETWEEN 0 AND total
$$;

CREATE FUNCTION observe_inventory_alerts(node uuid, sampled_at timestamptz) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    owner uuid;
    hostname text;
    item record;
    signal double precision;
BEGIN
    SELECT organization_id,name INTO STRICT owner,hostname FROM host_connections WHERE id=node;

    -- Absence is authoritative only when the corresponding subsystem returned a complete inventory.
    UPDATE alerts a SET resolved_at=clock_timestamp()
        FROM host_resources r WHERE r.host_id=node AND NOT r.present AND r.id=a.subject_id
        AND a.organization_id=owner AND a.kind IN ('vm.crashed','storage.unavailable','storage.capacity')
        AND a.resolved_at IS NULL;

    FOR item IN SELECT id,kind,observed_state->>'name' AS name,observed_state->>'status' AS state,observed_state AS data
        FROM host_resources WHERE host_id=node AND observed_at=sampled_at AND present AND observation_valid
    LOOP
        CASE item.kind
        WHEN 'vm' THEN
            PERFORM apply_alert_observation(owner,node,item.id,'vm.crashed','critical',item.name,
                CASE WHEN item.state='crashed' THEN true WHEN item.state IN ('running','stopped','suspended') THEN false END);
        WHEN 'storage' THEN
            PERFORM apply_alert_observation(owner,node,item.id,'storage.unavailable','critical',item.name,
                CASE WHEN item.state='unavailable' THEN true WHEN item.state='available' THEN false END);
            IF item.state='available' THEN
                signal := 100.0*(item.data->>'diskBytes')::double precision/nullif((item.data->>'totalDisk')::double precision,0);
                PERFORM apply_alert_observation(owner,node,item.id,'storage.capacity','warning',item.name,
                    CASE WHEN signal>=90 THEN true WHEN signal<=85 THEN false END);
            END IF;
        WHEN 'host' THEN
            signal := (item.data->>'memoryPressure')::double precision;
            PERFORM apply_alert_observation(owner,node,node,'host.memory-pressure','warning',hostname,
                CASE WHEN signal>=10 THEN true WHEN signal<=5 THEN false END);
            signal := observed_host_cpu(item.id,sampled_at);
            PERFORM apply_alert_observation(owner,node,node,'host.cpu-high','warning',hostname,
                CASE WHEN signal>=90 THEN true WHEN signal<=80 THEN false END);
        ELSE
            CONTINUE;
        END CASE;
    END LOOP;
END;
$$;
