#!/bin/sh
# Runs once, when the Postgres volume is empty. The API connects as "zencial", which owns its
# database but is not a superuser; citext and pg_trgm are trusted extensions, so it can create them.
set -e
psql -v ON_ERROR_STOP=1 -v pw="$APP_DB_PASSWORD" --username "$POSTGRES_USER" --dbname postgres <<'SQL'
create role zencial login password :'pw';
create database zencial owner zencial;
SQL
