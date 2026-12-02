ALTER TABLE users ALTER COLUMN email DROP NOT NULL;
ALTER TABLE users ADD COLUMN username text;
ALTER TABLE users ADD CONSTRAINT users_have_login CHECK (email IS NOT NULL OR username IS NOT NULL);
ALTER TABLE users ADD CONSTRAINT users_valid_username CHECK (username ~ '^[a-z][a-z0-9_-]{0,31}$');
CREATE UNIQUE INDEX users_username_unique ON users (username) WHERE username IS NOT NULL;
