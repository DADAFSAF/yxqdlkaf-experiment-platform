BEGIN;

-- GET /runs/{id}/report?version=... must resolve to exactly one report.
ALTER TABLE reports ADD CONSTRAINT reports_run_version_unique UNIQUE (run_id, version);

COMMIT;
