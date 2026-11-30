ALTER TABLE jobs
    ADD COLUMN phase text NOT NULL DEFAULT '' CHECK (phase IN ('','downloading','creating')),
    ADD COLUMN installation_media jsonb;
