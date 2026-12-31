\set ON_ERROR_STOP on
-- Run once from the postgres maintenance database. CREATE DATABASE cannot run in a transaction.
DO $check$
BEGIN
    IF current_database() <> 'postgres' OR current_user <> 'postgres' THEN
        RAISE EXCEPTION 'connect to postgres as postgres';
    END IF;
    IF EXISTS (SELECT FROM pg_database WHERE datname = 'experiment')
       OR EXISTS (SELECT FROM pg_roles WHERE rolname = 'experiment_app') THEN
        RAISE EXCEPTION 'experiment or experiment_app already exists; inspect before continuing';
    END IF;
END
$check$;

CREATE ROLE experiment_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;
CREATE DATABASE experiment OWNER postgres ENCODING 'UTF8' TEMPLATE template0;
REVOKE ALL ON DATABASE experiment FROM PUBLIC;
GRANT CONNECT ON DATABASE experiment TO experiment_app;
\connect experiment
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO experiment_app;
\l experiment
\du experiment_app
\dn+ public
