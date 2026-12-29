-- Only for the clean, disposable PostgreSQL service of the Go checks job.
-- pg_restore runs as the current owner. The scenario test grants INSERT
-- separately on its own restored scenario_versions table.
CREATE ROLE restore_reader LOGIN PASSWORD 'ephemeral_ci';
CREATE ROLE scenario_writer LOGIN PASSWORD 'ephemeral_ci';
CREATE DATABASE scenario_copy;
ALTER DEFAULT PRIVILEGES GRANT USAGE ON SCHEMAS TO restore_reader;
ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO restore_reader;
\connect scenario_copy
ALTER DEFAULT PRIVILEGES GRANT USAGE ON SCHEMAS TO scenario_writer;
ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO scenario_writer;
