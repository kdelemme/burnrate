-- ClickHouse users, settings profile and grants for the SLO manager.
-- Runs once, at first container start (empty data volume), as the admin user
-- created from CLICKHOUSE_USER / CLICKHOUSE_PASSWORD with
-- CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1.
--
-- DEV-ONLY PASSWORDS. They must match SLO_APP_PASSWORD / SLO_READER_PASSWORD
-- in .env.example. Change both places (and recreate the volume: `make nuke`)
-- for anything that is not a local dev stack.

CREATE DATABASE IF NOT EXISTS slo;
CREATE DATABASE IF NOT EXISTS logs;

-- Limits for user-supplied SQL fragments run by the worker and the
-- /slos/validate preview. readonly = 1 also forbids changing any setting.
CREATE SETTINGS PROFILE IF NOT EXISTS slo_reader_profile SETTINGS
    readonly = 1,
    max_execution_time = 30,
    max_rows_to_read = 2000000000;

-- slo_reader: readonly, SELECT on allowlisted source databases only.
-- One GRANT per database listed in SLO_SOURCE_DATABASES.
CREATE USER IF NOT EXISTS slo_reader
    IDENTIFIED WITH sha256_password BY 'slo_reader_dev_password'
    SETTINGS PROFILE 'slo_reader_profile';
GRANT SELECT ON logs.* TO slo_reader;
-- Identifier checks (table exists, timestamp column type).
GRANT SELECT ON system.columns TO slo_reader;

-- slo_app: read/write on the slo database only, no access to source data.
CREATE USER IF NOT EXISTS slo_app
    IDENTIFIED WITH sha256_password BY 'slo_app_dev_password';
GRANT SELECT, INSERT, ALTER DELETE ON slo.* TO slo_app;
