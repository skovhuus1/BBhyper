ALTER TABLE roles
    ADD COLUMN organization_id uuid REFERENCES organizations (id),
    ADD COLUMN revision integer NOT NULL DEFAULT 1 CHECK (revision > 0),
    DROP CONSTRAINT roles_name_key;

CREATE UNIQUE INDEX roles_system_name ON roles (lower(name)) WHERE organization_id IS NULL;
CREATE UNIQUE INDEX roles_organization_name ON roles (organization_id, lower(name)) WHERE organization_id IS NOT NULL;
CREATE INDEX role_assignments_role ON role_assignments (role_id);

INSERT INTO permissions (id) VALUES ('roles.manage');
INSERT INTO role_permissions (role_id, permission_id) VALUES ('super-admin', 'roles.manage');

CREATE FUNCTION check_custom_role_assignment() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    role_org uuid;
BEGIN
    SELECT organization_id INTO role_org FROM roles WHERE id = NEW.role_id;
    IF role_org IS NOT NULL AND (
        NEW.scope_kind <> 'organization' OR NEW.scope_id <> role_org OR NOT EXISTS (
            SELECT 1 FROM users WHERE id = NEW.user_id AND organization_id = role_org
        )
    ) THEN
        RAISE EXCEPTION 'custom role assignment belongs to another organization' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER custom_role_assignment_scope
    BEFORE INSERT OR UPDATE ON role_assignments
    FOR EACH ROW EXECUTE FUNCTION check_custom_role_assignment();
