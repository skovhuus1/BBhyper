CREATE TABLE cluster_policy (
 cluster_id uuid PRIMARY KEY REFERENCES host_clusters ON DELETE CASCADE,
 actor_id uuid NOT NULL REFERENCES users,
 mode text NOT NULL DEFAULT 'advisory' CHECK(mode IN ('advisory','automatic')),
 high integer NOT NULL DEFAULT 80 CHECK(high BETWEEN 20 AND 99),
 low integer NOT NULL DEFAULT 60 CHECK(low BETWEEN 1 AND high-5),
 cooldown_seconds integer NOT NULL DEFAULT 900 CHECK(cooldown_seconds BETWEEN 30 AND 86400),
 evacuate_hardware boolean NOT NULL DEFAULT false,
 consolidate boolean NOT NULL DEFAULT false,
 reserve_mib bigint NOT NULL CHECK(reserve_mib>0),
 checked_at timestamptz NOT NULL DEFAULT '-infinity',
 next_move timestamptz NOT NULL DEFAULT '-infinity',
 hot uuid REFERENCES host_connections ON DELETE SET NULL,
 standby uuid REFERENCES host_connections ON DELETE SET NULL,
 decision jsonb NOT NULL DEFAULT '{}'
);

CREATE VIEW cluster_pressure AS
SELECT h.cluster_id,h.id,h.status='reachable' AND h.last_contact BETWEEN now()-interval '2 minutes' AND now()+interval '30 seconds'
 AND v.observation_valid AND v.observed_at BETWEEN now()-interval '2 minutes' AND now()+interval '30 seconds' fresh,
 (v.observed_state->>'totalMemory')::bigint/1048576 capacity,
 (v.observed_state->>'memoryBytes')::bigint/1048576 used,
 EXISTS(SELECT FROM alerts a WHERE a.host_id=h.id AND a.organization_id=h.organization_id AND a.resolved_at IS NULL
 AND a.severity='critical' AND a.kind ~ '^(host|raid|disk|ecc|storage|memory)\.') alarm,
 NOT EXISTS(SELECT FROM host_resources g WHERE g.host_id=h.id AND g.present AND g.kind IN ('vm','container')
 AND (NOT g.observation_valid OR g.observed_state->>'status' IS DISTINCT FROM 'stopped' OR g.observed_at<now()-interval '2 minutes')) empty
FROM host_connections h LEFT JOIN host_resources v ON v.host_id=h.id AND v.external_id=h.agent_id::text AND v.kind='host' AND v.present
WHERE h.cluster_id IS NOT NULL;
