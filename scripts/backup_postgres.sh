#!/usr/bin/env bash
# backup_postgres.sh — PostgreSQL dump and local retention cleanup.
#
# Purpose: dump the PostgreSQL database, compress it with gzip, store it
#          in BACKUP_DIR, and prune local dumps older than RETENTION_HOURS.
# Output:  prints the full path of the new dump to stdout (everything else
#          goes to the log file).
#
# Steps:
#   1. Load configuration from .env; resolve paths and timestamp.
#   2. Create BACKUP_DIR if it does not exist.
#   3. Run pg_dump piped into gzip, writing to a .tmp file, then rename
#      atomically to the final dump path; exit 1 on failure.
#   4. Delete local *.sql.gz dumps older than RETENTION_HOURS.
#   5. Print the dump path to stdout.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENV_FILE="${SCRIPT_DIR}/../.env"

if [[ -f "$ENV_FILE" ]]; then
  set -a
  # shellcheck disable=SC1090
  source "$ENV_FILE"
  set +a
fi

LOG_FILE="${LOG_FILE:-/var/log/auto-backup.log}"
BACKUP_DIR="${BACKUP_DIR:-/opt/auto-backup/dumps}"
RETENTION_HOURS="${RETENTION_HOURS:-24}"
TIMESTAMP=$(date '+%Y%m%d_%H%M%S')
DUMP_FILE="${BACKUP_DIR}/${POSTGRES_DATABASE}_${TIMESTAMP}.sql.gz"

# Append one timestamped line to the shared backup log file.
log() {
  echo "[$(date '+%Y-%m-%d %H:%M:%S')] [dump] $1" >> "$LOG_FILE"
}

# --- Step 2: ensure the backup directory exists ---
mkdir -p "$BACKUP_DIR"

log "Starting backup of database '${POSTGRES_DATABASE}'"

# --- Step 3: pg_dump | gzip -> .tmp, then atomic rename ---
export PGPASSWORD="${POSTGRES_PASS}"

PG_DUMP_BIN="${PG_DUMP_BIN:-pg_dump}"

if "$PG_DUMP_BIN" -h "${POSTGRES_HOST}" -p "${POSTGRES_PORT}" -U "${POSTGRES_USER}" -d "${POSTGRES_DATABASE}" \
    | gzip > "${DUMP_FILE}.tmp"; then
  mv "${DUMP_FILE}.tmp" "${DUMP_FILE}"
  SIZE=$(du -h "${DUMP_FILE}" | cut -f1)
  log "Backup completed successfully: ${DUMP_FILE} (${SIZE})"
else
  rm -f "${DUMP_FILE}.tmp"
  log "ERROR: pg_dump failed"
  unset PGPASSWORD
  exit 1
fi

unset PGPASSWORD

# --- Step 4: prune local dumps older than RETENTION_HOURS ---
# (By that point they should already be safely stored on SharePoint.)
find "$BACKUP_DIR" -name "*.sql.gz" -type f -mmin "+$((RETENTION_HOURS * 60))" -print0 \
  | while IFS= read -r -d '' f; do
      rm -f "$f"
      log "Removed old local backup: $f"
    done

# --- Step 5: only the dump path goes to stdout; everything else is logged ---
echo "$DUMP_FILE"
