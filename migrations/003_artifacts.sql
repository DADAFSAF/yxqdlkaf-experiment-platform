BEGIN;

CREATE TABLE artifacts (
    artifact_id text PRIMARY KEY CHECK (artifact_id <> ''),
    file_id text NOT NULL CHECK (file_id <> ''),
    version bigint NOT NULL CHECK (version > 0),
    kind text NOT NULL CHECK (kind <> ''),
    schema_version text NOT NULL CHECK (schema_version <> ''),
    original_name text NOT NULL DEFAULT '',
    requested_file_id text,
    body_key text NOT NULL UNIQUE CHECK (body_key ~ '^[0-9a-f]{32}$'),
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    published_at timestamptz NOT NULL,
    expires_at timestamptz,
    retained boolean NOT NULL DEFAULT false,
    availability text NOT NULL CHECK (
        availability IN ('available', 'cleanup_pending', 'expired', 'missing', 'corrupt', 'excluded_from_backup')
    ),
    source_ref jsonb,
    upload_key text UNIQUE CHECK (upload_key <> ''),
    request_digest text NOT NULL CHECK (request_digest ~ '^[0-9a-f]{64}$'),
    producer_run text,
    producer_step text,
    producer_attempt text,
    producer_output text CHECK (producer_output <> ''),
    fact_id text NOT NULL DEFAULT '',
    UNIQUE (file_id, version),
    FOREIGN KEY (producer_run, producer_step, producer_attempt)
        REFERENCES attempts (run_id, step_key, attempt_id) MATCH FULL,
    CHECK (
        (upload_key IS NOT NULL AND producer_attempt IS NULL AND producer_output IS NULL AND fact_id = '' AND expires_at IS NOT NULL)
        OR
        (upload_key IS NULL AND producer_attempt IS NOT NULL AND producer_output IS NOT NULL AND expires_at IS NULL AND requested_file_id IS NULL)
    )
);

CREATE UNIQUE INDEX artifacts_runtime_publication
    ON artifacts (producer_attempt, producer_output, fact_id) WHERE producer_attempt IS NOT NULL;
CREATE INDEX artifacts_producer_run ON artifacts (producer_run) WHERE producer_run IS NOT NULL;

CREATE TABLE dataset_versions (
    dataset_id text NOT NULL CHECK (dataset_id <> ''),
    version text NOT NULL CHECK (version <> ''),
    manifest_artifact_id text NOT NULL REFERENCES artifacts,
    PRIMARY KEY (dataset_id, version)
);

CREATE TABLE artifact_uses (
    run_id text NOT NULL,
    step_key text NOT NULL,
    attempt_id text NOT NULL,
    input_slot text NOT NULL CHECK (input_slot <> ''),
    artifact_id text NOT NULL REFERENCES artifacts,
    bound_at timestamptz NOT NULL,
    released_at timestamptz,
    release_reason jsonb,
    PRIMARY KEY (attempt_id, input_slot),
    FOREIGN KEY (run_id, step_key, attempt_id) REFERENCES attempts (run_id, step_key, attempt_id),
    CHECK ((released_at IS NULL) = (release_reason IS NULL))
);

CREATE INDEX artifact_uses_active ON artifact_uses (artifact_id) WHERE released_at IS NULL;

ALTER TABLE attempts ADD UNIQUE (run_id, step_key, attempt_id, operation_id);

CREATE TABLE evidence (
    evidence_id text PRIMARY KEY CHECK (evidence_id <> ''),
    run_id text NOT NULL REFERENCES runs,
    attempt_id text,
    step_key text,
    operation_id text,
    artifact_id text REFERENCES artifacts,
    source_ref jsonb NOT NULL,
    observed_at timestamptz NOT NULL,
    observation_window jsonb,
    fact jsonb,
    gap_reason text,
    FOREIGN KEY (run_id, step_key, attempt_id, operation_id) REFERENCES attempts (run_id, step_key, attempt_id, operation_id),
    FOREIGN KEY (run_id, operation_id) REFERENCES attempts (run_id, operation_id),
    CHECK (attempt_id IS NULL OR (step_key IS NOT NULL AND operation_id IS NOT NULL)),
    CHECK (fact IS NOT NULL OR artifact_id IS NOT NULL OR gap_reason IS NOT NULL)
);

COMMIT;