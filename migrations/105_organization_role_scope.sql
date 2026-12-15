-- Validate standard roles at the same organization boundary as custom roles.
-- Historical out-of-scope grants remain inert and are never reassigned.
CREATE FUNCTION check_organization_role_scope() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.scope_kind = 'organization' AND NOT EXISTS (
        SELECT 1 FROM users WHERE id = NEW.user_id AND organization_id = NEW.scope_id
    ) THEN
        RAISE EXCEPTION 'organization role scope mismatch' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER organization_role_scope
    BEFORE INSERT OR UPDATE ON role_assignments
    FOR EACH ROW EXECUTE FUNCTION check_organization_role_scope();
