BEGIN;

CREATE TABLE scenario_versions (
    scenario_id text NOT NULL CHECK (scenario_id <> ''),
    version text NOT NULL CHECK (version <> ''),
    project_id text NOT NULL CHECK (btrim(project_id) <> ''),
    definition jsonb NOT NULL CHECK (jsonb_typeof(definition) = 'object'),
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    created_by text NOT NULL CHECK (created_by <> ''),
    created_at timestamptz NOT NULL,
    base_version text,
    copied_from_scenario_id text,
    copied_from_version text,
    PRIMARY KEY (scenario_id, version),
    UNIQUE (scenario_id, version, project_id),
    UNIQUE (scenario_id, base_version),
    FOREIGN KEY (scenario_id, base_version, project_id)
        REFERENCES scenario_versions (scenario_id, version, project_id),
    FOREIGN KEY (copied_from_scenario_id, copied_from_version)
        REFERENCES scenario_versions (scenario_id, version) MATCH FULL,
    CHECK (base_version IS NULL OR base_version <> version),
    CHECK (copied_from_scenario_id IS NULL OR
           copied_from_scenario_id <> scenario_id)
);

CREATE UNIQUE INDEX scenario_versions_one_root
    ON scenario_versions (scenario_id) WHERE base_version IS NULL;

CREATE TABLE plans (
    plan_id text PRIMARY KEY CHECK (plan_id <> ''),
    scenario_id text NOT NULL,
    scenario_version text NOT NULL,
    project_id text NOT NULL,
    snapshot jsonb NOT NULL CHECK (jsonb_typeof(snapshot) = 'object'),
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    submission_generation text NOT NULL CHECK (submission_generation <> ''),
    created_at timestamptz NOT NULL,
    FOREIGN KEY (scenario_id, scenario_version, project_id)
        REFERENCES scenario_versions (scenario_id, version, project_id)
);

COMMIT;