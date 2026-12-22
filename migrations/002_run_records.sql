BEGIN;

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
COMMIT;