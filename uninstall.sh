#!/usr/bin/env bash
# uninstall.sh — removal script for the auto-backup project (mirror of install.sh).
#
# Purpose: uninstall one or more auto-backup installations. Must be run
#          as root: sudo ./uninstall.sh
#
# Usage:
#   sudo ./uninstall.sh            stop + disable the timer and remove the
#                                  systemd units; KEEP dumps, .env and log.
#   sudo ./uninstall.sh --purge    also remove the install directory
#                                  (dumps/scripts/.env), the log file and the
#                                  service user. The `requests` Python package
#                                  is NOT removed (shared system dependency).
#   sudo ./uninstall.sh -y         skip the confirmation prompt (only asked
#                                  together with --purge).
#
# Discovery — nothing is hard-coded, installations are found via:
#   1. Every /opt/*/.install-manifest written by install.sh.
#   2. Fallback: scan /etc/systemd/system/*.service for units whose ExecStart
#      ends with scripts/run_backup.sh; the install dir, service user and log
#      file are derived from the unit and its .env.
# This also covers extra instances (e.g. a DEV unit pair) that share the
# backup_user account.
set -euo pipefail

SYSTEMD_UNIT_DIR="/etc/systemd/system"
RUNNER_SUFFIX="scripts/run_backup.sh"

PURGE=false
ASSUME_YES=false

usage() {
  cat <<'EOF'
Usage: sudo ./uninstall.sh [options]

Removes the auto-backup installation(s), discovered via their
.install-manifest (written by install.sh) or by scanning systemd units
whose ExecStart ends with scripts/run_backup.sh.

Options:
      --purge      Also remove the install directory (dumps, scripts, .env),
                   the log file, and the service user. Default: keep them.
  -y, --yes        Skip the confirmation prompt.
  -h, --help       Show this help and exit.

Note: dumps already uploaded to SharePoint/OneDrive are not affected, and
the `requests` Python package is left installed.
EOF
}

# --- Flags ---
while [[ $# -gt 0 ]]; do
  case "$1" in
    --purge)   PURGE=true ;;
    -y|--yes)  ASSUME_YES=true ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; echo >&2; usage >&2; exit 1 ;;
  esac
  shift
done

# --- Root check ---
if [[ $EUID -ne 0 ]]; then
  echo "Please run this script as root (sudo ./uninstall.sh)" >&2
  exit 1
fi

# --- Discovery ---
# Each record: INSTALL_DIR|LOG_FILE|SERVICE_USER|UNIT_SERVICE|UNIT_TIMER
INSTALLATIONS=()

# 1. Manifests written by install.sh.
for manifest in /opt/*/.install-manifest; do
  [[ -f "$manifest" ]] || continue
  INSTALL_DIR=""; LOG_FILE=""; SERVICE_USER=""; UNIT_SERVICE=""; UNIT_TIMER=""
  # shellcheck disable=SC1090
  source "$manifest"
  [[ -n "${INSTALL_DIR:-}" && -n "${UNIT_SERVICE:-}" ]] || continue
  INSTALLATIONS+=("${INSTALL_DIR}|${LOG_FILE:-}|${SERVICE_USER:-}|${UNIT_SERVICE}|${UNIT_TIMER:-${UNIT_SERVICE%.service}.timer}")
done

# 2. Fallback: scan systemd units for ExecStart=.../scripts/run_backup.sh.
if [[ ${#INSTALLATIONS[@]} -eq 0 ]]; then
  echo ">> No .install-manifest found — scanning $SYSTEMD_UNIT_DIR for backup units..."
  for unit in "$SYSTEMD_UNIT_DIR"/*.service; do
    [[ -f "$unit" ]] || continue
    exec_start="$(sed -nE 's/^[[:space:]]*ExecStart=//p' "$unit" | head -n1)"
    [[ "$exec_start" == */"$RUNNER_SUFFIX" ]] || continue
    unit_service="$(basename "$unit")"
    install_dir="${exec_start%/$RUNNER_SUFFIX}"
    service_user="$(sed -nE 's/^[[:space:]]*User=//p' "$unit" | head -n1)"
    log_file=""
    for env_file in "$install_dir/.env.cache" "$install_dir/.env"; do
      if [[ -f "$env_file" ]]; then
        log_file="$(sed -nE 's/^[[:space:]]*LOG_FILE=//p' "$env_file" | tail -n1)"
        [[ -n "$log_file" ]] && break
      fi
    done
    if [[ -z "$log_file" ]]; then
      guess="/var/log/$(basename "$install_dir").log"
      [[ -f "$guess" ]] && log_file="$guess"
    fi
    INSTALLATIONS+=("$install_dir|$log_file|$service_user|$unit_service|${unit_service%.service}.timer")
  done
fi

if [[ ${#INSTALLATIONS[@]} -eq 0 ]]; then
  echo ">> Nothing to uninstall: no manifest and no backup units found."
  exit 0
fi

# --- Confirmation (purge only; plain uninstall only stops the timer) ---
if [[ "$PURGE" == true && "$ASSUME_YES" != true ]]; then
  echo ">> Purge mode — the following installations will be removed (INCLUDING data):"
  for rec in "${INSTALLATIONS[@]}"; do
    IFS='|' read -r install_dir log_file service_user unit_service unit_timer <<< "$rec"
    dump_count=0
    if [[ -d "$install_dir/dumps" ]]; then
      dump_count="$(find "$install_dir/dumps" -name '*.sql.gz' -type f | wc -l)"
    fi
    size="$(du -sh "$install_dir" 2>/dev/null | cut -f1 || true)"
    echo "   - $install_dir  (${size:-?}, $dump_count dump file(s))"
    echo "     unit : $unit_service / $unit_timer"
    echo "     log  : ${log_file:-<unknown>}"
    echo "     user : ${service_user:-<unknown>}"
  done
  echo
  read -r -p "Type 'yes' to continue: " answer
  if [[ "$answer" != "yes" ]]; then
    echo ">> Aborted."
    exit 0
  fi
fi

# --- Uninstall each discovered installation ---
USERS_TO_DELETE=()

for rec in "${INSTALLATIONS[@]}"; do
  IFS='|' read -r install_dir log_file service_user unit_service unit_timer <<< "$rec"
  unit_timer="${unit_timer:-${unit_service%.service}.timer}"
  echo
  echo ">> Installation: $install_dir (unit $unit_service)"

  # 1. Stop + disable the timer.
  if systemctl list-unit-files "$unit_timer" --no-legend 2>/dev/null | grep -q .; then
    echo ">> Disabling timer $unit_timer..."
    systemctl disable --now "$unit_timer" 2>/dev/null || echo "   (timer was not active)"
  else
    echo "   (timer $unit_timer not installed — skipping)"
  fi

  # 2. Remove the unit files.
  echo ">> Removing systemd unit files..."
  rm -f "$SYSTEMD_UNIT_DIR/$unit_service" "$SYSTEMD_UNIT_DIR/$unit_timer"

  # 3. Purge data, log file, and remember the service user.
  if [[ "$PURGE" == true ]]; then
    if [[ -d "$install_dir" ]]; then
      echo ">> Removing install directory $install_dir..."
      rm -rf "$install_dir"
    else
      echo "   (install directory $install_dir already gone)"
    fi
    if [[ -n "$log_file" && -f "$log_file" ]]; then
      echo ">> Removing log file $log_file..."
      rm -f "$log_file"
    fi
    if [[ -n "$service_user" ]]; then
      already=false
      for u in ${USERS_TO_DELETE[@]+"${USERS_TO_DELETE[@]}"}; do
        [[ "$u" == "$service_user" ]] && already=true
      done
      [[ "$already" == false ]] && USERS_TO_DELETE+=("$service_user")
    fi
  fi
done

systemctl daemon-reload

# --- Remove the service user(s), purge only ---
for u in ${USERS_TO_DELETE[@]+"${USERS_TO_DELETE[@]}"}; do
  if id "$u" &>/dev/null; then
    echo ">> Removing service user $u..."
    userdel "$u" || echo "   WARNING: userdel $u failed (user may still be in use) — remove manually with: userdel $u"
  fi
done

echo
echo ">> Done."
echo "   Verify: systemctl list-unit-files '*backup*'   (backup units should be gone)"