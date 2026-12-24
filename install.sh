#!/usr/bin/env bash
# install.sh — one-time installer for the auto-backup project.
#
# Purpose: install the backup project under /opt/auto-backup as a systemd
#          timer-driven service. Must be run as root: sudo ./install.sh
#
# Steps:
#   1. Verify the script runs as root.
#   2. Create the backup_user system user if it does not exist.
#   3. Create the install and dumps directories.
#   4. Create the log file with correct ownership/permissions BEFORE the
#      service ever runs (avoids the first-run PermissionError).
#   5. Copy scripts and .env.example -> .env (kept as-is if it exists);
#      set ownership and permissions.
#   6. Install the Python dependency (requests) if missing.
#   7. Install the systemd units, reload systemd, and enable the timer.
set -euo pipefail

INSTALL_DIR="/opt/auto-backup"
LOG_FILE="/var/log/auto-backup.log"
SERVICE_USER="backup_user"
SRC_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# --- Step 1: root check ---
if [[ $EUID -ne 0 ]]; then
  echo "Please run this script as root (sudo ./install.sh)" >&2
  exit 1
fi

# --- Step 2: service user ---
echo ">> Creating service user (if needed)..."
if ! id "$SERVICE_USER" &>/dev/null; then
  useradd --system --no-create-home --shell /usr/sbin/nologin "$SERVICE_USER"
fi

# --- Step 3: directories ---
echo ">> Creating directories..."
mkdir -p "$INSTALL_DIR/scripts" "$INSTALL_DIR/dumps"

# --- Step 4: log file with correct permissions ---
# IMPORTANT: create the log file and set permissions BEFORE the service
# ever runs as backup_user, otherwise the first run fails with a
# PermissionError trying to open a log file that doesn't exist / isn't
# writable by that user.
echo ">> Creating log file with correct permissions..."
touch "$LOG_FILE"
chown "$SERVICE_USER:$SERVICE_USER" "$LOG_FILE"
chmod 664 "$LOG_FILE"

# --- Step 5: copy files and .env ---
echo ">> Copying files..."
cp "$SRC_DIR/scripts/"*.sh "$INSTALL_DIR/scripts/"
cp "$SRC_DIR/scripts/"*.py "$INSTALL_DIR/scripts/"
if [[ ! -f "$INSTALL_DIR/.env" ]]; then
  cp "$SRC_DIR/.env.example" "$INSTALL_DIR/.env"
else
  echo "   (existing $INSTALL_DIR/.env kept as-is)"
fi
chmod +x "$INSTALL_DIR/scripts/"*.sh
chmod 600 "$INSTALL_DIR/.env"

echo ">> Setting ownership..."
chown -R "$SERVICE_USER:$SERVICE_USER" "$INSTALL_DIR"

# --- Step 6: Python dependency ---
echo ">> Installing Python dependency (requests)..."
if ! python3 -c "import requests" &>/dev/null; then
  pip3 install --quiet requests || apt-get install -y python3-requests
fi

# --- Step 7: systemd units and timer ---
echo ">> Installing systemd units..."
cp "$SRC_DIR/systemd/auto-backup.service" /etc/systemd/system/
cp "$SRC_DIR/systemd/auto-backup.timer" /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now auto-backup.timer

echo
echo ">> Done."
echo "   Check timer status : systemctl status auto-backup.timer"
echo "   Check next run time: systemctl list-timers auto-backup.timer"
echo "   Test run manually  : sudo -u $SERVICE_USER $INSTALL_DIR/scripts/run_backup.sh"
echo "   Watch logs         : tail -f $LOG_FILE"
