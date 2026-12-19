#!/bin/sh
set -eu
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<'SQL'
\getenv api API_PASSWORD
\getenv backup BACKUP_PASSWORD
CREATE ROLE charger_api LOGIN PASSWORD :'api';
CREATE ROLE charger_backup LOGIN PASSWORD :'backup';
\i /db/schema.sql
\i /db/grants.sql
SQL
