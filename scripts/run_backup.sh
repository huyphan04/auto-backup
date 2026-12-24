#!/usr/bin/env bash
# run_backup.sh — backup orchestrator.
#
# Purpose: run one backup cycle: dump PostgreSQL, upload the dump to
#          SharePoint (primary), and optionally to OneDrive (secondary).
#          Invoked by auto-backup.service, triggered by auto-backup.timer
#          every 2 hours.
#
# Steps:
#   1. Load configuration from .env and resolve the log file path.
#   2. Run backup_postgres.sh and validate the produced dump file.
#   3. Upload the dump to SharePoint; exit 1 on failure.
#   4. If ONEDRIVE_ENABLED=true, upload a second copy to OneDrive
#      (failure only logs a WARNING; the SharePoint copy is primary).
#   5. Log the end of the cycle.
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

# Append one timestamped line to the shared backup log file.
log() { echo "[$(date '+%Y-%m-%d %H:%M:%S')] [run] $1" >> "$LOG_FILE"; }

# --- Step 2: create the dump ---
log "=== Backup cycle started ==="

DUMP_FILE=$("${SCRIPT_DIR}/backup_postgres.sh")

if [[ -z "$DUMP_FILE" || ! -f "$DUMP_FILE" ]]; then
  log "ERROR: backup script did not produce a valid dump file"
  exit 1
fi

# --- Step 3: upload to SharePoint (primary target) ---
log "Dump created: $DUMP_FILE, uploading to SharePoint..."

if python3 "${SCRIPT_DIR}/upload_sharepoint.py" "$DUMP_FILE"; then
  log "Upload succeeded for $DUMP_FILE"
else
  log "ERROR: upload failed for $DUMP_FILE (file kept locally for the next retry)"
  exit 1
fi

# --- Step 4: optional second copy to OneDrive ---
ONEDRIVE_ENABLED="${ONEDRIVE_ENABLED:-false}"
if [[ "${ONEDRIVE_ENABLED,,}" == "true" ]]; then
  log "Uploading $DUMP_FILE to OneDrive..."
  if python3 "${SCRIPT_DIR}/upload_onedrive.py" "$DUMP_FILE"; then
    log "OneDrive upload succeeded for $DUMP_FILE"
  else
    # The SharePoint copy is the primary one: a OneDrive failure is only
    # logged as a WARNING, and the dump stays local for RETENTION_HOURS.
    log "WARNING: OneDrive upload failed for $DUMP_FILE (kept locally)"
  fi
fi

# --- Step 5: cycle finished ---
log "=== Backup cycle finished ==="
