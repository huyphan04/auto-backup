#!/usr/bin/env bash
# usage: mkenv.sh <install_dir> <backup_file_name> [retention_hours] [db_name]
# Writes <install_dir>/.env for the verify scenarios (name quoted like a
# user would quote it in .env when it contains spaces).
D="$1"; NAME="$2"; RET="${3:-24}"; DB="${4:-scorex_test}"
mkdir -p "$D/dumps"
cat > "$D/.env" <<EOF
POSTGRES_HOST=127.0.0.1
POSTGRES_PORT=5432
POSTGRES_USER=verify
POSTGRES_PASS=verify_pass
POSTGRES_DATABASE=$DB
BACKUP_DIR=$D/dumps
RETENTION_HOURS=$RET
LOG_FILE=$D/backup.log
BACKUP_FILE_NAME="$NAME"
PG_DUMP_BIN=pg_dump
EOF
echo "wrote $D/.env:"
cat "$D/.env"