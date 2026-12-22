BEGIN;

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

COMMIT;