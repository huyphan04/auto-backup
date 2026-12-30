#!/usr/bin/env bash
# Idempotent verify-environment setup: postgres role + test db + data.
set -u
service postgresql start 2>/dev/null || pg_ctlcluster 16 main start
sleep 1
su postgres -c "psql -qf /tmp/setup.sql"
echo "--- connect as verify over TCP:"
PGPASSWORD=verify_pass psql -h 127.0.0.1 -U verify -d scorex_test -tAc "SELECT count(*) FROM backup_check;"
echo "--- pg_dump smoke:"
PGPASSWORD=verify_pass pg_dump -h 127.0.0.1 -U verify -d scorex_test | head -3