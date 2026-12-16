CREATE TABLE vm_tags (
 resource_id uuid REFERENCES host_resources(id) ON DELETE CASCADE,
 tag text CHECK (tag ~ '^[a-z0-9][a-z0-9_.-]{0,62}$'),
 PRIMARY KEY(resource_id,tag)
);
ALTER TABLE backup_plans ADD COLUMN selection_tag text NOT NULL DEFAULT ''
 CHECK(selection_tag='' OR selection_tag ~ '^[a-z0-9][a-z0-9_.-]{0,62}$');
DROP INDEX backup_plan_runs_active;
CREATE INDEX backup_plan_runs_active ON backup_plan_runs(plan_id) WHERE status='running';
CREATE TABLE backup_selections (
 plan_id uuid REFERENCES backup_plans ON DELETE CASCADE,
 scheduled timestamptz NOT NULL,
 vm_id uuid NOT NULL,
 outcome text NOT NULL,
 job_id uuid REFERENCES jobs ON DELETE SET NULL,
 PRIMARY KEY(plan_id,scheduled,vm_id)
);

CREATE TABLE vm_rpo (
 resource_id uuid PRIMARY KEY REFERENCES host_resources ON DELETE CASCADE,
 revision uuid NOT NULL DEFAULT gen_random_uuid(),
 minutes integer NOT NULL CHECK(minutes BETWEEN 1 AND 525600)
);
CREATE INDEX protection_history ON jobs(host_id,(request->>'vmId'),created_at DESC)
 WHERE kind IN ('backup.create','vm.storage.replicate','vm.storage.replicate-peer');
CREATE VIEW vm_protection AS
SELECT h.organization_id,h.id host_id,v.external_id vm_id,coalesce(p.minutes,1440) rpo_minutes,
 b.point_id,b.backup_at,b.verified_at,b.tested_at,a.status last_backup_status,
 CASE WHEN b.backup_at IS NULL THEN 'unprotected'
 WHEN b.backup_at+make_interval(mins=>coalesce(p.minutes,1440))<=now() THEN 'expired'
 ELSE 'current' END backup_rpo,
 l.local_at,l.peer_at,l.last_replication_status,
 CASE WHEN greatest(l.local_at,l.peer_at) IS NULL THEN 'unprotected'
 WHEN greatest(l.local_at,l.peer_at)+make_interval(mins=>coalesce(p.minutes,1440))<=now() THEN 'expired'
 ELSE 'current' END replication_rpo
FROM host_resources v JOIN host_connections h ON h.id=v.host_id
LEFT JOIN vm_rpo p ON p.resource_id=v.id
LEFT JOIN LATERAL (
 SELECT status FROM jobs WHERE host_id=h.id AND kind='backup.create' AND request->>'vmId'=v.external_id
 ORDER BY created_at DESC,id DESC LIMIT 1
) a ON true
LEFT JOIN LATERAL (
 SELECT j.result->>'pointId' point_id,j.created_at backup_at,
 (SELECT max(c.finished_at) FROM jobs c WHERE c.host_id=h.id AND c.status='completed' AND c.kind='backup.verify'
 AND c.request->>'pointId'=j.result->>'pointId' AND c.request->>'repositoryId'=j.request->>'repositoryId') verified_at,
 (SELECT max(c.finished_at) FROM jobs c WHERE c.host_id=h.id AND c.status='completed' AND c.kind='backup.check'
 AND c.request->>'pointId'=j.result->>'pointId' AND c.request->>'repositoryId'=j.request->>'repositoryId') tested_at
 FROM jobs j WHERE j.host_id=h.id AND j.kind='backup.create' AND j.request->>'vmId'=v.external_id
 AND j.status='completed' AND j.result->>'pointId' IS NOT NULL ORDER BY j.created_at DESC,j.id DESC LIMIT 1
) b ON true
LEFT JOIN LATERAL (
 SELECT max(created_at) FILTER(WHERE kind='vm.storage.replicate' AND status='completed') local_at,
 max(created_at) FILTER(WHERE kind='vm.storage.replicate-peer' AND status='completed') peer_at,
 (array_agg(status ORDER BY created_at DESC,id DESC))[1] last_replication_status
 FROM jobs WHERE host_id=h.id AND kind IN ('vm.storage.replicate','vm.storage.replicate-peer') AND request->>'vmId'=v.external_id
) l ON true WHERE v.kind='vm' AND v.present;
