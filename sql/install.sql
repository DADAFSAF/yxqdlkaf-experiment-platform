-- New database only. Run with psql -X -v generation=... -f sql/install.sql
\set ON_ERROR_STOP on
BEGIN;
CREATE TABLE platform_schema_migrations (
    version integer PRIMARY KEY, filename text NOT NULL, sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    applied_at timestamptz NOT NULL DEFAULT statement_timestamp()
);
CREATE TABLE platform_first_start (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    generation text NOT NULL CHECK (octet_length(generation) BETWEEN 1 AND 254
        AND generation = btrim(generation) AND generation !~ '[,:[:cntrl:]]')
);
INSERT INTO platform_first_start(generation) VALUES (:'generation');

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

CREATE TABLE runs (
    run_id text PRIMARY KEY CHECK (run_id <> ''),
    plan_id text NOT NULL REFERENCES plans,
    retry_of text REFERENCES runs,
    group_key text,
    status text NOT NULL CHECK (status <> ''),
    outcome_reason text,
    outcome_event_seq bigint,
    stop_requested boolean NOT NULL DEFAULT false,
    cleanup jsonb NOT NULL DEFAULT '{}'::jsonb,
    accepted_at timestamptz NOT NULL,
    run_deadline_at timestamptz NOT NULL CHECK (run_deadline_at > accepted_at),
    started_at timestamptz,
    finished_at timestamptz,
    slot_released_at timestamptz,
    artifact_retention_ms bigint NOT NULL CHECK (artifact_retention_ms > 0),
    CHECK (retry_of IS NULL OR retry_of <> run_id)
);

CREATE TABLE step_runs (
    run_id text NOT NULL REFERENCES runs,
    step_key text NOT NULL CHECK (step_key <> ''),
    ordinal integer NOT NULL CHECK (ordinal > 0),
    status text NOT NULL CHECK (status <> ''),
    ready_at timestamptz,
    schedulable_at timestamptz,
    step_deadline_at timestamptz,
    effective_at timestamptz,
    ended_at timestamptz,
    error_code text,
    PRIMARY KEY (run_id, step_key),
    UNIQUE (run_id, ordinal)
);

CREATE TABLE attempts (
    attempt_id text PRIMARY KEY CHECK (attempt_id <> ''),
    run_id text NOT NULL,
    step_key text NOT NULL,
    operation_type text NOT NULL CHECK (operation_type <> ''),
    attempt_no integer NOT NULL CHECK (attempt_no > 0),
    operation_id text NOT NULL CHECK (operation_id <> ''),
    provider_ref jsonb NOT NULL,
    executor_ref jsonb NOT NULL,
    binding jsonb NOT NULL,
    binding_digest text NOT NULL CHECK (binding_digest ~ '^[0-9a-f]{64}$'),
    external_handle jsonb,
    status text NOT NULL CHECK (status <> ''),
    deadline_at timestamptz NOT NULL,
    receipt jsonb,
    intent jsonb,
    intent_digest text CHECK (intent_digest ~ '^[0-9a-f]{64}$'),
    external_idem_key text,
    request_spec jsonb,
    request_spec_digest text CHECK (request_spec_digest ~ '^[0-9a-f]{64}$'),
    FOREIGN KEY (run_id, step_key) REFERENCES step_runs,
    UNIQUE (run_id, step_key, operation_type, attempt_no),
    UNIQUE (run_id, operation_id),
    UNIQUE (run_id, step_key, attempt_id),
    CHECK ((intent IS NULL) = (intent_digest IS NULL)), CHECK ((request_spec IS NULL) = (request_spec_digest IS NULL))
);

CREATE TABLE requests (
    request_id text PRIMARY KEY CHECK (request_id <> ''),
    source text NOT NULL CHECK (source <> ''),
    operation text NOT NULL CHECK (operation <> ''),
    idem_key text NOT NULL CHECK (idem_key <> ''),
    request_digest text NOT NULL CHECK (request_digest ~ '^[0-9a-f]{64}$'),
    run_id text NOT NULL REFERENCES runs,
    operation_id text,
    reconcile_id text,
    accepted_at timestamptz NOT NULL,
    traceparent text,
    tracestate text,
    FOREIGN KEY (run_id, operation_id) REFERENCES attempts (run_id, operation_id),
    CHECK ((operation = 'reconcile') = (operation_id IS NOT NULL AND reconcile_id IS NOT NULL)),
    CHECK (operation = 'reconcile' OR (operation_id IS NULL AND reconcile_id IS NULL))
);

CREATE UNIQUE INDEX requests_run_admission_key ON requests (operation, idem_key)
    WHERE operation = 'submit';
CREATE UNIQUE INDEX requests_run_control_key ON requests (operation, run_id, idem_key)
    WHERE operation IN ('cancel', 'reevaluate');
CREATE UNIQUE INDEX requests_reconcile_key ON requests (operation, run_id, operation_id, idem_key)
    WHERE operation = 'reconcile';

CREATE TABLE run_events (
    run_id text NOT NULL REFERENCES runs,
    seq bigint NOT NULL CHECK (seq > 0),
    step_key text,
    attempt_id text,
    kind text NOT NULL CHECK (kind <> ''),
    occurred_at timestamptz NOT NULL,
    observed_at timestamptz NOT NULL,
    payload jsonb NOT NULL,
    internal_request_id text,
    result_id text,
    PRIMARY KEY (run_id, seq),
    FOREIGN KEY (run_id, step_key) REFERENCES step_runs,
    FOREIGN KEY (run_id, step_key, attempt_id) REFERENCES attempts (run_id, step_key, attempt_id),
    CHECK (attempt_id IS NULL OR step_key IS NOT NULL)
);

CREATE UNIQUE INDEX run_events_execution_call_identity
    ON run_events (run_id, internal_request_id) WHERE kind = 'execution_call_recorded';

CREATE UNIQUE INDEX run_events_execution_receipt_identity
    ON run_events (run_id, internal_request_id, result_id) WHERE kind = 'execution_receipt_recorded';

CREATE UNIQUE INDEX run_events_execution_receipt_conflict
    ON run_events (run_id, internal_request_id, result_id, (payload->>'candidate_digest'))
    WHERE kind = 'execution_receipt_conflict';

ALTER TABLE runs ADD FOREIGN KEY (run_id, outcome_event_seq)
    REFERENCES run_events (run_id, seq);

CREATE TABLE resource_leases (
    resource_key text NOT NULL CHECK (resource_key <> ''),
    owner_run text NOT NULL REFERENCES runs,
    mode text NOT NULL CHECK (mode <> ''),
    expires_at timestamptz,
    release_state text NOT NULL CHECK (release_state <> ''),
    released_at timestamptz,
    receipt_ref jsonb,
    PRIMARY KEY (resource_key, owner_run)
);

CREATE TABLE run_recovery_cases (
    recovery_id text PRIMARY KEY CHECK (recovery_id <> ''),
    run_id text NOT NULL REFERENCES runs,
    operation_id text NOT NULL,
    fact_key text NOT NULL CHECK (fact_key <> ''),
    opened_at timestamptz NOT NULL,
    closed_at timestamptz,
    FOREIGN KEY (run_id, operation_id) REFERENCES attempts (run_id, operation_id),
    UNIQUE (run_id, operation_id, fact_key)
);

CREATE INDEX run_recovery_open ON run_recovery_cases (run_id) WHERE closed_at IS NULL;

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

CREATE TABLE evaluations (
    evaluation_id text PRIMARY KEY,
    run_id text NOT NULL REFERENCES runs,
    rule_version text NOT NULL,
    state text NOT NULL CHECK (state IN ('pending','running','completed','failed')),
    initial boolean NOT NULL DEFAULT false,
    recovery_attempts integer NOT NULL DEFAULT 0 CHECK (recovery_attempts >= 0),
    failure_code text,
    fixed_inputs jsonb NOT NULL,
    dimensions jsonb,
    evidence_refs jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at timestamptz NOT NULL
);

CREATE UNIQUE INDEX evaluations_first_for_run ON evaluations (run_id) WHERE initial;

CREATE TABLE baselines (
    baseline_id text PRIMARY KEY,
    run_id text NOT NULL REFERENCES runs,
    report_id text NOT NULL,
    report_version text NOT NULL,
    evaluation_id text NOT NULL REFERENCES evaluations,
    compare_contract jsonb NOT NULL,
    created_at timestamptz NOT NULL
);

CREATE TABLE reports (
    report_id text NOT NULL,
    version text NOT NULL,
    run_id text NOT NULL REFERENCES runs,
    evaluation_id text NOT NULL UNIQUE REFERENCES evaluations,
    body jsonb NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (report_id,version)
);

ALTER TABLE baselines ADD FOREIGN KEY (report_id,report_version) REFERENCES reports (report_id,version);

CREATE TABLE retrospectives (
    retrospective_id text NOT NULL,
    version text NOT NULL,
    source_ref jsonb NOT NULL,
    body jsonb NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (retrospective_id,version)
);

CREATE TABLE retrospective_reports (
    retrospective_id text NOT NULL,
    retrospective_version text NOT NULL,
    report_id text NOT NULL,
    report_version text NOT NULL,
    PRIMARY KEY (retrospective_id,retrospective_version,report_id,report_version),
    FOREIGN KEY (retrospective_id,retrospective_version) REFERENCES retrospectives (retrospective_id,version),
    FOREIGN KEY (report_id,report_version) REFERENCES reports (report_id,version)
);

-- GET /runs/{id}/report?version=... must resolve to exactly one report.
ALTER TABLE reports ADD CONSTRAINT reports_run_version_unique UNIQUE (run_id, version);

ALTER TABLE artifacts ADD COLUMN upload_project_id text
    CHECK (upload_project_id IS NULL OR (upload_key IS NOT NULL AND upload_project_id <> ''));
CREATE INDEX artifacts_uploaded_samples ON artifacts
    (upload_project_id, published_at DESC, file_id DESC, version DESC)
    WHERE upload_project_id IS NOT NULL;

UPDATE artifacts
SET retained = true
WHERE upload_project_id IS NOT NULL AND upload_key IS NOT NULL
  AND kind IN ('project-script', 'parameter-template') AND schema_version = 'v1'
  AND availability = 'available' AND NOT retained AND expires_at > CURRENT_TIMESTAMP;

INSERT INTO platform_schema_migrations(version, filename, sha256) VALUES
(1, '001_scenario_and_plan.sql', '0a3cf4f0a1ddd4e0898828799fb607f48d0a3341c28d194c6721f1c38c675930'),
(2, '002_run_records.sql', '803c2fd7ab971d27be0e5bcae40a47d5506e238a5d4a1e5dee4a4789858ae5da'),
(3, '003_artifacts.sql', '5bc0b1603286f2a04a28d8aa25c8cb7322dfe2dd1ab3457e9a0d2ad7e11d49bd'),
(4, '004_evaluation_and_reports.sql', '4d7b7e87e5544ad0f06a6ad445f59bfb8bec842e1176eff28e846cf57e9b70cd'),
(5, '005_report_run_version.sql', '80641588e9a59f1c95a5b6dd77ee390277f542232742ed6d70265c341cd2ff18'),
(6, '006_uploaded_samples.sql', '15e6f8b5962782bdde6ec9ea976cd66f0c88d993ec8869d5cb25ae878ec10f22'),
(7, '007_retain_project_files.sql', 'ed0f9960d54b9dd2eb2b495d60309d9e704aba0b4b18b5e9b481d04aa25c9847');
\ir verify.sql
COMMIT;
