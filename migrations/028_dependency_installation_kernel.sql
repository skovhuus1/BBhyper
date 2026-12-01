ALTER TABLE node_dependency_installations
    ADD COLUMN kernel jsonb CHECK (kernel IS NULL OR jsonb_typeof(kernel) = 'object');
