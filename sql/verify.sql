-- Read-only. Also invoked before the installation commits.
\set ON_ERROR_STOP on
DO $verify$
BEGIN
    IF EXISTS (
        SELECT 1 FROM (VALUES
(1, '001_scenario_and_plan.sql', '0a3cf4f0a1ddd4e0898828799fb607f48d0a3341c28d194c6721f1c38c675930'),
(2, '002_run_records.sql', '803c2fd7ab971d27be0e5bcae40a47d5506e238a5d4a1e5dee4a4789858ae5da'),
(3, '003_artifacts.sql', '5bc0b1603286f2a04a28d8aa25c8cb7322dfe2dd1ab3457e9a0d2ad7e11d49bd'),
(4, '004_evaluation_and_reports.sql', '4d7b7e87e5544ad0f06a6ad445f59bfb8bec842e1176eff28e846cf57e9b70cd'),
(5, '005_report_run_version.sql', '80641588e9a59f1c95a5b6dd77ee390277f542232742ed6d70265c341cd2ff18'),
(6, '006_uploaded_samples.sql', '15e6f8b5962782bdde6ec9ea976cd66f0c88d993ec8869d5cb25ae878ec10f22'),
(7, '007_retain_project_files.sql', 'ed0f9960d54b9dd2eb2b495d60309d9e704aba0b4b18b5e9b481d04aa25c9847')
        ) expected(version, filename, sha256)
        FULL JOIN platform_schema_migrations actual USING (version, filename, sha256)
        WHERE actual.version IS NULL OR expected.version IS NULL
    ) THEN
        RAISE EXCEPTION 'migration ledger differs from the release';
    END IF;
    IF EXISTS (SELECT 1 FROM unnest(ARRAY['scenario_versions','plans','runs','step_runs','attempts','requests','run_events','resource_leases','run_recovery_cases','artifacts','dataset_versions','artifact_uses','evidence','evaluations','baselines','reports','retrospectives','retrospective_reports']) AS t(name)
               WHERE to_regclass(format('%I.%I',current_schema(),name)) IS NULL) THEN
        RAISE EXCEPTION 'missing platform tables';
    END IF;
END
$verify$;
