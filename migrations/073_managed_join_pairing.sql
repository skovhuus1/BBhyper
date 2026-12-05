INSERT INTO permissions (id) VALUES ('nodes.install-pxe');
INSERT INTO role_permissions (role_id, permission_id) VALUES ('super-admin', 'nodes.install-pxe');

CREATE TABLE node_installer_registrations (
    id uuid PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations (id),
    actor_id uuid NOT NULL REFERENCES users (id),
    bmc_launch_id uuid UNIQUE REFERENCES bmc_installer_launches (id),
    system_uuid uuid NOT NULL,
    version text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (id, organization_id),
    CHECK (bmc_launch_id IS NULL OR bmc_launch_id=id)
);

INSERT INTO node_installer_registrations (id,organization_id,actor_id,bmc_launch_id,system_uuid,version,created_at)
    SELECT l.id,l.organization_id,l.actor_id,l.id,l.system_uuid,l.version,l.created_at
    FROM bmc_installer_launches l JOIN managed_node_joins j ON j.launch_id=l.id;

ALTER TABLE managed_node_joins
    DROP CONSTRAINT managed_node_joins_launch_id_fkey,
    ADD CONSTRAINT managed_join_installation FOREIGN KEY (launch_id,datacenter_organization_id)
        REFERENCES node_installer_registrations (id,organization_id),
    ADD COLUMN delivery_digest bytea UNIQUE CHECK (delivery_digest IS NULL OR octet_length(delivery_digest)=32),
    ADD COLUMN delivery_payload bytea,
    ADD CONSTRAINT managed_join_delivery_state CHECK (
        (delivery_digest IS NULL AND delivery_payload IS NULL) OR
        (delivery_digest IS NOT NULL AND delivery_payload IS NOT NULL AND grant_digest IS NOT NULL)
    );

CREATE INDEX node_installer_pxe_history ON node_installer_registrations (organization_id, created_at DESC, id)
    WHERE bmc_launch_id IS NULL;
