-- What Studio keeps for a project: its saved SQL scripts and their folders. The schema belongs
-- to meta and is not an interface: applications and Studio go through meta's routes.
REVOKE ALL ON SCHEMA baseveo_studio FROM PUBLIC;

CREATE TABLE baseveo_studio.folders (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 255),
    -- Null at the top. Without ON DELETE, a folder that holds something cannot be deleted.
    parent_id uuid REFERENCES baseveo_studio.folders (id),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT folders_name_taken UNIQUE NULLS NOT DISTINCT (parent_id, name)
);

CREATE TABLE baseveo_studio.scripts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    folder_id uuid REFERENCES baseveo_studio.folders (id),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 255),
    content text NOT NULL CHECK (octet_length(content) <= 1048576),
    favorite boolean NOT NULL DEFAULT false,
    -- 'logs' is reserved for the saved queries of the logs explorer.
    kind text NOT NULL DEFAULT 'sql' CHECK (kind IN ('sql', 'logs')),
    -- The account that saved it; null in a self-hosted project, which has a single one.
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX scripts_folder_id ON baseveo_studio.scripts (folder_id);
