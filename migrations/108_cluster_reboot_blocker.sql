-- Use the same observation for display and locked admission. Never approve
-- a transition from the preview alone. The caller serializes on host_clusters.
CREATE FUNCTION cluster_reboot_blocker(p_cluster uuid,p_org uuid,p_target uuid,p_operation uuid)
RETURNS text LANGUAGE sql STABLE AS $$
 SELECT CASE
 WHEN p_cluster IS NULL THEN NULL
 WHEN EXISTS(SELECT 1 FROM host_connections h JOIN jobs j ON j.host_id=h.id
   WHERE h.cluster_id=p_cluster AND h.organization_id=p_org AND j.organization_id=p_org
   AND j.id IS DISTINCT FROM p_operation
   AND (j.kind='host.restart' OR (j.kind='update.boot' AND j.request->>'action'='reboot'))
   AND (j.status IN ('queued','running','retrying','recovery_required')
        OR (j.status='completed' AND j.kind='update.boot' AND j.cluster_reboot_pending)))
 THEN 'reservation'
 WHEN EXISTS(SELECT 1 FROM host_connections h WHERE h.cluster_id=p_cluster AND h.organization_id=p_org
   AND (h.status<>'reachable' OR h.last_contact IS NULL OR h.last_contact<now()-interval '2 minutes'
        OR h.last_contact>now()+interval '30 seconds'
        OR (h.id<>p_target AND (h.boot_update_seen_at IS NULL OR h.boot_update_seen_at>now()+interval '30 seconds'
          OR h.boot_update_seen_at<now()-interval '2 minutes' OR h.boot_update IS NULL))))
 THEN 'observation'
 WHEN EXISTS(SELECT 1 FROM host_connections h WHERE h.cluster_id=p_cluster AND h.organization_id=p_org
   AND h.id<>p_target AND h.boot_update->'update'->>'state' IN ('rebooting','failed','reboot_failed','recovery_required'))
 THEN 'health'
 WHEN EXISTS(SELECT 1 FROM host_resources r WHERE r.host_id=p_target AND r.present AND r.kind IN ('vm','container')
   AND (NOT r.observation_valid OR r.observed_at<now()-interval '2 minutes' OR r.observed_at>now()+interval '30 seconds'
     OR COALESCE(r.observed_state->>'status','')<>'stopped'))
 THEN 'guests'
 END
$$;
