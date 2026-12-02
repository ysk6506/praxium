#!/bin/sh
# Runs once, when the PostgreSQL image starts on an empty data folder (its entrypoint runs every file of
# /docker-entrypoint-initdb.d at that time and never again). It makes the role the Praxium server logs in as, and the
# database of that role (ADR-0136):
#
#   - LOGIN with the password of the secret praxium-postgres-auth (read from the environment, so that it is on no
#     command line);
#   - CREATEROLE, because the server makes a role for every sensitivity level of every KG it makes, and takes them away when
#     the KG is deleted (ADR-0113). It needs no more: not SUPERUSER, no CREATEDB, no REPLICATION;
#   - the owner of its database, which it needs to run its own migrations (ADR-0083).
#
# The role already exists in a database made another way? Then this file does not run: see "CREATEROLE" in the guide for
# the commands to run by hand.
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname postgres <<'EOSQL'
-- The password is in the statement below: keep it out of the log, which would show a statement that fails.
SET log_min_error_statement = 'panic';
\getenv app_password PRAXIUM_DB_PASSWORD
CREATE ROLE praxium LOGIN CREATEROLE NOSUPERUSER NOCREATEDB NOREPLICATION PASSWORD :'app_password';
CREATE DATABASE praxium OWNER praxium;
REVOKE CONNECT ON DATABASE praxium FROM PUBLIC;
EOSQL
