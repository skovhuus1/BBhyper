ALTER TABLE users ADD COLUMN directory_id text,
 ADD COLUMN directory_subject text,
 ADD COLUMN directory_dn text,
 ADD COLUMN directory_until timestamptz,
 ADD CONSTRAINT unique_directory_member UNIQUE(directory_id,directory_subject),
 ADD CONSTRAINT directory_identity CHECK (
 (directory_id IS NULL AND directory_subject IS NULL AND directory_dn IS NULL AND directory_until IS NULL)
 OR (directory_id IS NOT NULL AND directory_subject IS NOT NULL AND directory_dn IS NOT NULL AND directory_until IS NOT NULL AND password_hash='!directory'));
