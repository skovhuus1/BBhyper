-- Match both resource kind and id. A VM's identity is the inventory row,
-- never a name or an external identifier which can repeat on another host.
CREATE VIEW inventory_scopes AS
WITH objects (org,kind,id,label,dc,cluster,host) AS (
 SELECT organization_id,'datacenter',id,name,id,NULL::uuid,NULL::uuid FROM datacenters
 UNION ALL SELECT organization_id,'cluster',id,name,datacenter_id,id,NULL FROM host_clusters
 UNION ALL SELECT organization_id,'host',id,name,datacenter_id,cluster_id,id FROM host_connections
 UNION ALL SELECT organization_id,'backup-server',id,name,datacenter_id,cluster_id,id
   FROM host_connections WHERE capabilities->>'installationRole'='backup'
 UNION ALL SELECT h.organization_id,r.kind,r.id,COALESCE(NULLIF(r.observed_state->>'name',''),r.external_id),h.datacenter_id,h.cluster_id,h.id
   FROM host_resources r JOIN host_connections h ON h.id=r.host_id
   WHERE r.kind IN ('vm','container','storage') AND r.present AND r.observation_valid
)
SELECT org,kind,id,label,dc,cluster,host FROM objects;

CREATE FUNCTION validate_inventory_scope() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.scope_kind <> 'organization' AND NOT EXISTS (
   SELECT 1 FROM users u JOIN inventory_scopes s ON s.org=u.organization_id
   WHERE u.id=NEW.user_id AND s.kind=NEW.scope_kind AND s.id=NEW.scope_id
 ) THEN
   RAISE EXCEPTION 'unknown or foreign inventory scope' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER inventory_assignment_scope BEFORE INSERT OR UPDATE ON role_assignments
 FOR EACH ROW EXECUTE FUNCTION validate_inventory_scope();
