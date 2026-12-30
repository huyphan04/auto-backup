#!/usr/bin/env bash
# install.sh — one-time installer for the auto-backup project.
#
# Purpose: install the backup project under /opt/auto-backup as a systemd
#          timer-driven service. Must be run as root: sudo ./install.sh
#
# Usage:
#   sudo ./install.sh            run the preflight (dry-run) checks first;
#                                the actual install only proceeds when every
#                                check passes.
#   sudo ./install.sh --dry-run  run the preflight checks only and print what
#                                would be done — nothing is changed.
#   sudo ./install.sh -h         show help.
#
# Steps (after a passing preflight):
#   1. Verify the script runs as root.
#   2. Create the backup_user system user if it does not exist.
#   3. Create the install and dumps directories.
#   4. Create the log file with correct ownership/permissions BEFORE the
#      service ever runs (avoids the first-run PermissionError).
#   5. Copy scripts and .env.example -> .env (kept as-is if it exists);
#      set ownership and permissions.
#   6. Install the Python dependency (requests) if missing.
#   7. Render the systemd unit templates with the actual values and
#      install them, reload systemd, and enable the timer.
#   8. Write .install-manifest (single source of truth for uninstall.sh).
set -euo pipefail

INSTALL_DIR="/opt/auto-backup"
LOG_FILE="/var/log/auto-backup.log"
SERVICE_USER="backup_user"
PROJECT_NAME="auto-backup"
UNIT_NAME="auto-backup"
INTERVAL_HOURS="4"
SRC_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

DRY_RUN=false
ERRORS=0

usage() {
  cat <<'EOF'
Usage: sudo ./install.sh [options]

Installs the auto-backup project under /opt/auto-backup as a systemd
timer-driven service. A preflight (dry-run) phase runs first: the actual
install only proceeds when every check passes.

Options:
      --dry-run, -n   Run the preflight checks only and print what would be
                      done; change nothing on the system.
  -h, --help          Show this help and exit.
EOF
}

# --- Flags ---
while [[ $# -gt 0 ]]; do
  case "$1" in
    --dry-run|-n) DRY_RUN=true ;;
    -h|--help)    usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; echo >&2; usage >&2; exit 1 ;;
  esac
  shift
done

# Read a value from the installed .env.cache (preferred) or .env file
# (last occurrence wins); fall back to the given default when unset or empty.
env_value() {
  local key="$1" default="$2" value="" f
  for f in "$INSTALL_DIR/.env.cache" "$INSTALL_DIR/.env"; do
    if [[ -f "$f" ]]; then
      value="$(sed -nE "s/^[[:space:]]*${key}=//p" "$f" | tail -n1)"
      if [[ -n "$value" ]]; then
        break
      fi
    fi
  done
  echo "${value:-$default}"
}

# Render a systemd unit template with the actual values.
# $1 = template, $2 = destination
render_unit() {
  sed -e "s|__PROJECT_NAME__|$PROJECT_NAME|g" \
      -e "s|__SERVICE_USER__|$SERVICE_USER|g" \
      -e "s|__INSTALL_DIR__|$INSTALL_DIR|g" \
      -e "s|__INTERVAL_HOURS__|$INTERVAL_HOURS|g" \
      "$1" > "$2"
}

# --- Preflight helpers ---

# run <description> <command...> — execute a mutating command; in dry-run
# mode only print what would run.
run() {
  local desc="$1"; shift
  if [[ "$DRY_RUN" == true ]]; then
    echo "   [dry-run] $desc"
    echo "             would run: $*"
  else
    "$@"
  fi
}

fail() {
  echo "  [FAIL] $1"
  ERRORS=$((ERRORS+1))
}

ok() {
  echo "  [ok]   $1"
}

# --- Preflight (dry-run phase): validate everything WITHOUT changing the
# system. Runs in both --dry-run and normal mode; the install only proceeds
# when it reports zero failures.
preflight() {
  echo ">> Preflight checks (dry-run phase)..."
  echo

  # 1. Root.
  if [[ $EUID -eq 0 ]]; then
    ok "running as root"
  else
    fail "running as root (use: sudo ./install.sh)"
  fi

  # 2. Source files.
  local f missing=false
  for f in "$SRC_DIR/.env.example" \
           "$SRC_DIR/systemd/service.template" \
           "$SRC_DIR/systemd/timer.template"; do
    if [[ -f "$f" ]]; then
      ok "source file: ${f#"$SRC_DIR"/}"
    else
      fail "source file: ${f#"$SRC_DIR"/} (missing)"
      missing=true
    fi
  done
  local sh_count py_count
  sh_count="$(find "$SRC_DIR/scripts" -maxdepth 1 -name '*.sh' -type f 2>/dev/null | wc -l)"
  py_count="$(find "$SRC_DIR/scripts" -maxdepth 1 -name '*.py' -type f 2>/dev/null | wc -l)"
  if [[ "$sh_count" -gt 0 ]]; then
    ok "shell scripts in scripts/ ($sh_count file(s))"
  else
    fail "shell scripts in scripts/ (none found)"; missing=true
  fi
  if [[ "$py_count" -gt 0 ]]; then
    ok "python scripts in scripts/ ($py_count file(s))"
  else
    fail "python scripts in scripts/ (none found)"; missing=true
  fi

  # 3. systemd available.
  if command -v systemctl &>/dev/null; then
    ok "systemctl available"
  else
    fail "systemctl available"; missing=true
  fi
  if [[ -d /run/systemd/system ]]; then
    ok "systemd is running (/run/systemd/system)"
  else
    fail "systemd is running (/run/systemd/system missing)"
  fi

  # 4. Python dependency path: requests importable, or a fallback installer.
  if command -v python3 &>/dev/null; then
    ok "python3 available"
  else
    fail "python3 available"; missing=true
  fi
  if python3 -c "import requests" &>/dev/null; then
    ok "python 'requests' module importable"
  elif command -v pip3 &>/dev/null || command -v apt-get &>/dev/null; then
    ok "'requests' missing — fallback installer available (pip3/apt-get)"
  else
    fail "'requests' missing and no fallback installer (pip3/apt-get)"
  fi

  # 5. Service user / useradd.
  if command -v useradd &>/dev/null; then
    ok "useradd available"
  else
    fail "useradd available"; missing=true
  fi
  if id "$SERVICE_USER" &>/dev/null; then
    echo "  [info] user $SERVICE_USER already exists — kept as-is"
  else
    echo "  [info] user $SERVICE_USER will be created"
  fi

  # 6. Log file location writable.
  if [[ -w /var/log ]]; then
    ok "/var/log writable (log file: $LOG_FILE)"
  else
    fail "/var/log writable (log file: $LOG_FILE)"
  fi

  # 7. .env state (informational; .env.example presence already checked).
  if [[ -f "$INSTALL_DIR/.env" ]]; then
    echo "  [info] $INSTALL_DIR/.env exists — kept as-is"
  elif [[ "$missing" == false ]]; then
    echo "  [info] $INSTALL_DIR/.env will be created from .env.example"
  fi

  # 8. Templates render without leftover placeholders.
  local tmp
  tmp="$(mktemp -d)"
  if render_unit "$SRC_DIR/systemd/service.template" "$tmp/service.unit" && \
     render_unit "$SRC_DIR/systemd/timer.template"   "$tmp/timer.unit"; then
    if grep -qE '__[A-Z_]+__' "$tmp/service.unit" "$tmp/timer.unit"; then
      fail "templates render without leftover __PLACEHOLDER__ tokens"
    else
      ok "templates render without leftover __PLACEHOLDER__ tokens"
    fi
    # Warning-only sanity check (does not count as a failure): the rendered
    # units reference the future install paths, so warnings are expected.
    if command -v systemd-analyze &>/dev/null && [[ -d /run/systemd/system ]]; then
      local verify_out
      verify_out="$(systemd-analyze verify "$tmp/service.unit" "$tmp/timer.unit" 2>&1 || true)"
      if [[ -n "$verify_out" ]]; then
        echo "  [warn] systemd-analyze verify:"
        echo "$verify_out" | sed 's/^/         /'
      fi
    fi
  else
    fail "templates render (render_unit failed)"
  fi
  rm -rf "$tmp"

  echo
  if (( ERRORS > 0 )); then
    echo ">> Preflight result: $ERRORS failure(s)."
  else
    echo ">> Preflight result: all checks passed."
  fi
}

# ============================================================================
# Main flow: preflight first — install only when the dry-run phase passes.
# ============================================================================

preflight
echo

if (( ERRORS > 0 )); then
  echo ">> Preflight FAILED — nothing was installed." >&2
  echo "   Fix the failed check(s) above and re-run." >&2
  exit 1
fi

if [[ "$DRY_RUN" == true ]]; then
  echo ">> Dry run passed — no changes were made."
  echo "   To install for real, run: sudo ./install.sh"
  exit 0
fi

echo ">> Preflight passed — installing..."
echo

# --- Step 1: root check (hard requirement for the install phase) ---
if [[ $EUID -ne 0 ]]; then
  echo "Please run this script as root (sudo ./install.sh)" >&2
  exit 1
fi

# --- Step 2: service user ---
echo ">> Creating service user (if needed)..."
if ! id "$SERVICE_USER" &>/dev/null; then
  run "useradd --system --no-create-home --shell /usr/sbin/nologin $SERVICE_USER" \
    useradd --system --no-create-home --shell /usr/sbin/nologin "$SERVICE_USER"
else
  echo "   (user $SERVICE_USER already exists)"
fi

# --- Step 3: directories ---
echo ">> Creating directories..."
run "mkdir -p $INSTALL_DIR/scripts $INSTALL_DIR/dumps" \
  mkdir -p "$INSTALL_DIR/scripts" "$INSTALL_DIR/dumps"

# --- Step 4: log file with correct permissions ---
# IMPORTANT: create the log file and set permissions BEFORE the service
# ever runs as backup_user, otherwise the first run fails with a
# PermissionError trying to open a log file that doesn't exist / isn't
# writable by that user.
echo ">> Creating log file with correct permissions..."
run "touch $LOG_FILE" touch "$LOG_FILE"
run "chown $SERVICE_USER:$SERVICE_USER $LOG_FILE" \
  chown "$SERVICE_USER:$SERVICE_USER" "$LOG_FILE"
run "chmod 664 $LOG_FILE" chmod 664 "$LOG_FILE"

# --- Step 5: copy files and .env ---
echo ">> Copying files..."
run "cp scripts/*.sh and scripts/*.py to $INSTALL_DIR/scripts/" \
  bash -c "cp '$SRC_DIR'/scripts/*.sh '$SRC_DIR'/scripts/*.py '$INSTALL_DIR/scripts/'"
if [[ ! -f "$INSTALL_DIR/.env" ]]; then
  run "cp .env.example -> $INSTALL_DIR/.env" \
    cp "$SRC_DIR/.env.example" "$INSTALL_DIR/.env"
else
  echo "   (existing $INSTALL_DIR/.env kept as-is)"
fi
run "chmod +x $INSTALL_DIR/scripts/*.sh" \
  bash -c "chmod +x '$INSTALL_DIR'/scripts/*.sh"
run "chmod 600 $INSTALL_DIR/.env" chmod 600 "$INSTALL_DIR/.env"

echo ">> Setting ownership..."
run "chown -R $SERVICE_USER:$SERVICE_USER $INSTALL_DIR" \
  chown -R "$SERVICE_USER:$SERVICE_USER" "$INSTALL_DIR"

# --- Manifest: single source of truth for uninstall.sh ---
echo ">> Writing install manifest..."
if [[ "$DRY_RUN" == true ]]; then
  echo "   [dry-run] would write $INSTALL_DIR/.install-manifest"
else
  cat > "$INSTALL_DIR/.install-manifest" <<EOF
# Written by install.sh — consumed by uninstall.sh.
INSTALL_DIR=$INSTALL_DIR
BACKUP_DIR=$(env_value BACKUP_DIR "$INSTALL_DIR/dumps")
LOG_FILE=$(env_value LOG_FILE "$LOG_FILE")
SERVICE_USER=$SERVICE_USER
UNIT_SERVICE=$UNIT_NAME.service
UNIT_TIMER=$UNIT_NAME.timer
EOF
  chown "$SERVICE_USER:$SERVICE_USER" "$INSTALL_DIR/.install-manifest"
  chmod 644 "$INSTALL_DIR/.install-manifest"
fi

# --- Step 6: Python dependency ---
echo ">> Installing Python dependency (requests)..."
if ! python3 -c "import requests" &>/dev/null; then
  run "pip3 install requests (fallback: apt-get install python3-requests)" \
    bash -c "pip3 install --quiet requests || apt-get install -y python3-requests"
else
  echo "   (requests already importable — skipping)"
fi

# --- Step 7: systemd units (rendered from templates) and timer ---
echo ">> Installing systemd units..."
# render_unit is a shell function, so it cannot go through run()/bash -c.
if [[ "$DRY_RUN" == true ]]; then
  echo "   [dry-run] would render $UNIT_NAME.service + $UNIT_NAME.timer into /etc/systemd/system/"
else
  render_unit "$SRC_DIR/systemd/service.template" "/etc/systemd/system/$UNIT_NAME.service"
  render_unit "$SRC_DIR/systemd/timer.template" "/etc/systemd/system/$UNIT_NAME.timer"
fi
run "systemctl daemon-reload" systemctl daemon-reload
run "systemctl enable --now $UNIT_NAME.timer" systemctl enable --now "$UNIT_NAME.timer"

echo
echo ">> Done."
echo "   Check timer status : systemctl status $UNIT_NAME.timer"
echo "   Check next run time: systemctl list-timers $UNIT_NAME.timer"
echo "   Test run manually  : sudo -u $SERVICE_USER $INSTALL_DIR/scripts/run_backup.sh"
echo "   Check GSheet sync  : sudo -u $SERVICE_USER python3 $INSTALL_DIR/scripts/sync_env.py --dry-run"
echo "   Watch logs         : tail -f $LOG_FILE"
echo "   Uninstall          : sudo ./uninstall.sh         (keep data)"
echo "                        sudo ./uninstall.sh --purge (remove everything)"