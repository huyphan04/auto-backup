#!/usr/bin/env bash
# run_backup.sh — backup orchestrator.
#
# Purpose: run one backup cycle: sync project config from Google Sheet into
#          .env.cache (falling back to cached .env.cache if sync fails),
#          dump PostgreSQL, upload the dump to SharePoint (primary), and
#          optionally to OneDrive (secondary).
#          Invoked by auto-backup.service, triggered by auto-backup.timer
#          every 4 hours.
#
# Steps:
#   1. Load bootstrap configuration from .env (GSHEET_SYNC_URL,
#      GSHEET_CLIENT_ID, GSHEET_SYNC_TOKEN, GSHEET_WORKSHEET).
#   2. Sync configuration from Google Sheet to .env.cache when
#      GSHEET_SYNC_URL is configured; fall back to existing .env.cache on
#      network/API errors.
#   3. Load .env.cache and ensure LOG_FILE is writable (fall back to
#      /var/log/auto-backup.log otherwise).
#   4. Run backup_postgres.sh and validate the produced dump file.
#   5. Upload the dump to SharePoint (skipped when SHAREPOINT_ENABLED=false);
#      exit 1 on failure.
#   6. If ONEDRIVE_ENABLED=true, upload a second copy to OneDrive
#      (failure only logs a WARNING; the SharePoint copy is primary).
#   7. Log the end of the cycle.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENV_FILE="${SCRIPT_DIR}/../.env"
CACHE_FILE="${SCRIPT_DIR}/../.env.cache"
DEFAULT_LOG_FILE="/var/log/auto-backup.log"

if [[ -f "$ENV_FILE" ]]; then
  set -a
  # shellcheck disable=SC1090
  source "$ENV_FILE"
  set +a
fi

# Accept the common typo GSJEET_WORKSHEET until renamed in .env.
if [[ -z "${GSHEET_WORKSHEET:-}" && -n "${GSJEET_WORKSHEET:-}" ]]; then
  GSHEET_WORKSHEET="$GSJEET_WORKSHEET"
  export GSHEET_WORKSHEET
fi

SYNC_WARNING=""
if [[ -n "${GSHEET_SYNC_URL:-}" ]]; then
  if ! python3 "${SCRIPT_DIR}/sync_env.py" --env-file "$ENV_FILE" --output "$CACHE_FILE" --quiet; then
    if [[ -f "$CACHE_FILE" ]]; then
      SYNC_WARNING="Google Sheet sync failed; falling back to existing cache ${CACHE_FILE}"
    else
      echo "ERROR: Google Sheet sync failed and no cache file exists at ${CACHE_FILE}" >&2
      exit 1
    fi
  fi
fi

if [[ -f "$CACHE_FILE" ]]; then
  set -a
  # shellcheck disable=SC1090
  source "$CACHE_FILE"
  set +a
fi

LOG_WARNING=""
LOG_FILE="${LOG_FILE:-$DEFAULT_LOG_FILE}"
if ! (touch "$LOG_FILE" 2>/dev/null && [[ -w "$LOG_FILE" ]]); then
  if [[ "$LOG_FILE" != "$DEFAULT_LOG_FILE" ]] && (touch "$DEFAULT_LOG_FILE" 2>/dev/null && [[ -w "$DEFAULT_LOG_FILE" ]]); then
    LOG_WARNING="Configured LOG_FILE '${LOG_FILE}' is not writable; falling back to '${DEFAULT_LOG_FILE}'"
    LOG_FILE="$DEFAULT_LOG_FILE"
  fi
fi
export LOG_FILE

# Append one timestamped line to the shared backup log file.
log() { echo "[$(date '+%Y-%m-%d %H:%M:%S')] [run] $1" >> "$LOG_FILE"; }

# --- Step 4: create the dump ---
log "=== Backup cycle started ==="
if [[ -n "$SYNC_WARNING" ]]; then
  log "WARNING: $SYNC_WARNING"
fi
if [[ -n "$LOG_WARNING" ]]; then
  log "WARNING: $LOG_WARNING"
fi

DUMP_FILE=$("${SCRIPT_DIR}/backup_postgres.sh")

if [[ -z "$DUMP_FILE" || ! -f "$DUMP_FILE" ]]; then
  log "ERROR: backup script did not produce a valid dump file"
  exit 1
fi

# --- Step 5: upload to SharePoint (primary target) ---
SHAREPOINT_ENABLED="${SHAREPOINT_ENABLED:-true}"
if [[ "${SHAREPOINT_ENABLED,,}" == "true" ]]; then
  log "Dump created: $DUMP_FILE, uploading to SharePoint..."

  if python3 "${SCRIPT_DIR}/upload_sharepoint.py" "$DUMP_FILE"; then
    log "Upload succeeded for $DUMP_FILE"
  else
    log "ERROR: upload failed for $DUMP_FILE (file kept locally for the next retry)"
    exit 1
  fi
else
  log "Dump created: $DUMP_FILE (SharePoint upload disabled via SHAREPOINT_ENABLED=false)"
fi

# --- Step 6: optional second copy to OneDrive ---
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

# --- Step 7: cycle finished ---
log "=== Backup cycle finished ==="
