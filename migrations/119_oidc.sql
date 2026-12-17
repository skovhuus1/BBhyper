ALTER TABLE users ADD COLUMN oidc_issuer text, ADD COLUMN oidc_subject text,
 ADD CONSTRAINT unique_oidc_user UNIQUE(oidc_issuer,oidc_subject),
 ADD CONSTRAINT oidc_identity CHECK (
 (oidc_issuer IS NULL AND oidc_subject IS NULL)
 OR (oidc_issuer IS NOT NULL AND oidc_subject IS NOT NULL AND oidc_issuer<>'' AND oidc_subject<>'' AND directory_id IS NULL AND password_hash='!oidc'));

CREATE FUNCTION revoke_changed_oidc_access() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF OLD.oidc_issuer IS DISTINCT FROM NEW.oidc_issuer OR OLD.oidc_subject IS DISTINCT FROM NEW.oidc_subject THEN
  DELETE FROM sessions WHERE user_id=NEW.id;
  DELETE FROM api_tokens WHERE created_by=NEW.id;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER revoke_oidc_access AFTER UPDATE OF oidc_issuer,oidc_subject ON users
 FOR EACH ROW EXECUTE FUNCTION revoke_changed_oidc_access();
