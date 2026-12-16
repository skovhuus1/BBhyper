CREATE TABLE node_history (
 sequence bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 organization_id uuid NOT NULL, host_id uuid NOT NULL, agent_id uuid NOT NULL,
 occurred_at timestamptz NOT NULL, event text NOT NULL, subject text NOT NULL, state text NOT NULL,
 forwarded_at timestamptz
);
CREATE INDEX node_history_queue ON node_history(sequence) WHERE forwarded_at IS NULL;
CREATE INDEX node_history_source ON node_history(organization_id,host_id,occurred_at DESC);
CREATE FUNCTION record_node_event() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_TABLE_NAME='job_events' THEN
  INSERT INTO node_history(organization_id,host_id,agent_id,occurred_at,event,subject,state)
   SELECT j.organization_id,h.id,h.agent_id,NEW.occurred_at,j.kind,j.id::text,NEW.status
   FROM jobs j JOIN host_connections h ON h.id=j.host_id WHERE j.id=NEW.job_id;
 ELSE
  INSERT INTO node_history(organization_id,host_id,agent_id,occurred_at,event,subject,state)
  VALUES(NEW.organization_id,NEW.id,NEW.agent_id,NEW.last_attempt,'host.connection',NEW.id::text,NEW.status);
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER history_job AFTER INSERT ON job_events FOR EACH ROW EXECUTE FUNCTION record_node_event();
CREATE TRIGGER history_host AFTER UPDATE OF status ON host_connections FOR EACH ROW
 WHEN(OLD.status IS DISTINCT FROM NEW.status) EXECUTE FUNCTION record_node_event();

-- Only complete, aligned five-minute windows. HA reserves the largest remaining hosts.
CREATE FUNCTION capacity_projection(org uuid, fleet uuid, horizon_minutes integer, extra_vm_mib bigint[],
 failures integer DEFAULT 0, reserve_hosts integer DEFAULT 1)
RETURNS TABLE(samples bigint,last_sample timestamptz,holdout_mae_mib numeric,forecast_mib numeric,
 lower_mib numeric,upper_mib numeric,added_mib numeric,capacity_mib numeric,ha_reserve_mib numeric,
 safe_headroom_mib numeric,assessment text)
LANGUAGE plpgsql STABLE AS $$
BEGIN
 IF horizon_minutes IS NULL OR horizon_minutes NOT BETWEEN 1 AND 10080 OR failures IS NULL OR failures<0 OR
 reserve_hosts IS NULL OR reserve_hosts<0 OR extra_vm_mib IS NULL OR
 EXISTS(SELECT FROM unnest(extra_vm_mib) n WHERE n<=0 OR n IS NULL) THEN
 RAISE EXCEPTION 'Invalid capacity scenario'; END IF;
 RETURN QUERY WITH hosts AS (
 SELECT v.id,(v.observed_state->>'totalMemory')::numeric/1048576 cap,
 row_number() OVER(ORDER BY (v.observed_state->>'totalMemory')::numeric DESC,h.id) pos
 FROM host_connections h LEFT JOIN host_resources v ON v.host_id=h.id AND v.kind='host' AND v.present AND v.observation_valid
 WHERE h.organization_id=org AND h.cluster_id=fleet
 ), windows AS (
 SELECT date_bin('5 minutes',m.observed_at,timestamptz '2000-01-01 UTC') t,h.id,avg((m.counters->>'memoryBytes')::numeric)/1048576 used
 FROM hosts h JOIN resource_metric_samples m ON m.resource_id=h.id
 WHERE m.observed_at BETWEEN now()-interval '7 days' AND now() AND m.counters->>'memoryBytes' IS NOT NULL GROUP BY 1,2
 ), series AS (
 SELECT t,extract(epoch FROM t-now())/60 x,sum(used) y FROM windows GROUP BY t HAVING count(*)=(SELECT count(*) FROM hosts)
 ), split AS (
 SELECT *,row_number() OVER(ORDER BY t DESC)<=greatest(2,count(*) OVER()/5) held FROM series
 ), train AS (
 SELECT regr_slope(y,x) a,regr_intercept(y,x) b FROM split WHERE NOT held
 ), fit AS (
 SELECT count(*) n,max(t) recent,avg(abs(y-(a*x+b))) FILTER(WHERE held) mae,
 max(abs(y-(a*x+b))) FILTER(WHERE held) uncertainty,
 regr_slope(y,x)*horizon_minutes+regr_intercept(y,x) pred FROM split CROSS JOIN train
 ), scenario AS (
 SELECT coalesce((SELECT sum(n) FROM unnest(extra_vm_mib) n),0) added,
 coalesce(sum(cap) FILTER(WHERE pos>failures),0) capacity,
 coalesce(sum(cap) FILTER(WHERE pos>failures AND pos<=failures::bigint+reserve_hosts),0) reserved,
 count(*)>failures::bigint+reserve_hosts AND count(cap)=count(*) valid FROM hosts
 ), report AS (
 SELECT *,CASE WHEN n>=10 THEN greatest(pred,0)+added END projected,n>=10 AND recent>=now()-interval '15 minutes' AND valid reliable FROM scenario CROSS JOIN fit
 )
 SELECT n,recent,round(mae::numeric,2),round(projected::numeric,2),CASE WHEN n>=10 THEN round(greatest(0,projected-uncertainty)::numeric,2) END,
 round((projected+uncertainty)::numeric,2),added,capacity,reserved,
 CASE WHEN reliable THEN floor((capacity-reserved-projected-uncertainty)::numeric) END,
 CASE WHEN NOT valid THEN 'insufficient_capacity' WHEN NOT reliable THEN 'insufficient_history'
 WHEN capacity-reserved<projected+uncertainty THEN 'risk' ELSE 'within_reserve' END FROM report;
END $$;
