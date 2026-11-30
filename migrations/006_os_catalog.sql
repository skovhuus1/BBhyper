CREATE TABLE os_catalog_sources (
    id text PRIMARY KEY,
    verified_at timestamptz NOT NULL
);

CREATE TABLE os_catalog_images (
    id text PRIMARY KEY,
    source_id text NOT NULL REFERENCES os_catalog_sources (id),
    image jsonb NOT NULL,
    offered boolean NOT NULL DEFAULT true
);
CREATE INDEX os_catalog_images_offered_idx ON os_catalog_images (source_id) WHERE offered;
