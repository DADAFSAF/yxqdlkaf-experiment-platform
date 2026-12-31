\set ON_ERROR_STOP on
BEGIN;
SET LOCAL search_path = public;
DO $check$
BEGIN
    IF current_database() <> 'experiment' THEN
        RAISE EXCEPTION 'expected experiment database';
    END IF;
END
$check$;
\ir verify.sql
GRANT SELECT ON platform_schema_migrations TO experiment_app;
GRANT SELECT, DELETE ON platform_first_start TO experiment_app;
GRANT SELECT, INSERT, UPDATE ON
    scenario_versions, plans, runs, step_runs, attempts, requests, run_events,
    resource_leases, run_recovery_cases, artifacts, dataset_versions, artifact_uses,
    evidence, evaluations, baselines, reports, retrospectives, retrospective_reports
TO experiment_app;
COMMIT;
