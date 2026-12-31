# auto-backup

Single Go binary that runs on a Linux VPS via systemd every 4 hours, syncs per-project config from a Google Sheet, dumps enabled sources (PostgreSQL, MySQL/MariaDB, MongoDB, nginx), uploads archives to SharePoint and/or OneDrive via Microsoft Graph, and sends a completion summary notification via Discord and/or Telegram.

## Prerequisites (on the VPS)

- Linux with `systemd` (`systemctl`, `useradd`)
- Only the client CLI for each database you enable:
  - PostgreSQL: `pg_dump` (`postgresql-client`)
  - MySQL / MariaDB: `mysqldump` or `mariadb-dump`
  - MongoDB: `mongodump` (`mongodb-database-tools`)
  - nginx: no external tool required (built-in tar+gzip)

## Templates (initial setup)

All copy-paste setup files:

| File | Where to copy/paste |
|---|---|
| [templates/Code.gs](templates/Code.gs) | Google Sheet → **Extensions → Apps Script** (`Code.gs`), includes the server tab generator menu |
| [.env.example](.env.example) | `/opt/auto-backup/.env` on the VPS (4 bootstrap keys only) |

## Step 1: Set up the Google Sheet

All project config (database credentials, nginx paths, Azure AD, SharePoint/OneDrive targets, retention) lives in Google Sheet — the VPS only stores 4 bootstrap keys.

1. Open your Google Sheet → **Extensions** → **Apps Script**.
2. Paste [templates/Code.gs](templates/Code.gs) into `Code.gs` and save.
3. Run `initAccessSheet()` once in Apps Script (or reload the Sheet → **Auto-Backup → Init `_access` tab**) to create the `_access` tab (`client_id | token_hash | allowed_projects | status | last_used_at | note`).
4. Click **Deploy → New deployment** (type: **Web app**):
   - **Execute as**: `Me`
   - **Who has access**: `Anyone` *(required for unattended VPS access; authentication is enforced by `_access`)*
   - Copy the Web App URL (`GSHEET_SYNC_URL`).
5. Create one worksheet tab per server (tab name = project/server name, e.g. `vps-app-prod`):
   - Reload the Sheet → **Auto-Backup → Tạo tab server mới**, enter the server tab name.
   - The script creates `KEY | VALUE | MÔ TẢ` with default values, `SERVER_NAME`/`SERVER_IP` fields (used in Discord/Telegram notifications; `SERVER_IP` auto-detects the VPS interface IP if left blank), checkboxes for flags, and `NGINX_ENABLED` pre-checked (SSL is always excluded; uncheck if the server has no nginx).
   - Tick the DB checkbox(es) to back up, fill the yellow input cells (cells turn red when their group is enabled and still empty).
   - For existing tabs after template updates, run **Auto-Backup → Bổ sung biến còn thiếu vào tab hiện tại** (never overwrites existing values).
6. Generate a client token pair (no `.env` or network needed — do **not** invent a random `token_hash` by hand):
   ```bash
   # On Linux with the built binary:
   ./auto-backup sync --generate-token --client-id vps-app-prod

   # Or from source on any OS:
   go run . sync --generate-token --client-id vps-app-prod
   ```
   The command prints three values:
   - `GSHEET_CLIENT_ID` → put in `/opt/auto-backup/.env` on the VPS **and** in `_access.client_id`
   - `GSHEET_SYNC_TOKEN` (64-char hex secret) → put **only** in `/opt/auto-backup/.env` on the VPS (**never** paste into the Sheet)
   - `token_hash` (`sha256:<64-lowercase-hex>`) → put **only** in `_access.token_hash`
7. Add one row per VPS to the `_access` tab:

   | Column | Required? | What to enter | Example |
   |---|---|---|---|
   | `client_id` | Yes | Unique name for this VPS (must match `GSHEET_CLIENT_ID` in VPS `.env`) | `vps-app-prod` |
   | `token_hash` | Yes | Exact `sha256:<64-lowercase-hex>` printed by `--generate-token` (not the raw token) | `sha256:9f86d0...` |
   | `allowed_projects` | Yes | Exact worksheet tab name(s) this VPS may read, comma-separated, or `*` for all non-`_` tabs | `project-a` or `project-a,project-b` or `*` |
   | `status` | Yes | Select `approved` from dropdown *(anything else, e.g. `pending` or `revoked`, is denied immediately)* | `approved` |
   | `last_used_at` | Leave blank | Auto-updated with an ISO-8601 UTC timestamp by Apps Script on each successful sync | *(empty)* |
   | `note` | Optional | Free-text description for humans | `App server Singapore` |

   > To revoke a VPS immediately, change its `status` to `revoked` or delete its row.

## Step 2: Set up Microsoft Entra ID (SharePoint / OneDrive)

One app registration covers both SharePoint and OneDrive using the client credentials flow.

1. **Microsoft Entra admin center** (`https://entra.microsoft.com`) → **Identity → Applications → App registrations → New registration**:
   - **Name**: e.g. `auto-backup`
   - **Supported account types**: *Accounts in this organizational directory only (Single tenant)*
   - **Redirect URI**: leave empty
   - Note down **Directory (tenant) ID** (`TENANT_ID`) and **Application (client) ID** (`CLIENT_ID`).
2. **Certificates & secrets → Client secrets → New client secret**:
   - Copy the secret **Value** immediately (`CLIENT_SECRET`).
3. **API permissions → Add a permission → Microsoft Graph → Application permissions**:
   - Select **`Files.ReadWrite.All`** → **Add permissions**.
   - Click **Grant admin consent for \<tenant\>** (without this, Graph returns `403 Forbidden`).
4. Fill these keys in your Google Sheet project tab:
   - Required: `TENANT_ID`, `CLIENT_ID`, `CLIENT_SECRET`
   - SharePoint (enabled by default): `SHAREPOINT_ENABLED=true`, `SHAREPOINT_HOSTNAME`, `SHAREPOINT_SITE_PATH`, `SHAREPOINT_FOLDER`
   - OneDrive (optional): `ONEDRIVE_ENABLED=true`, `ONEDRIVE_USER` (licensed tenant user UPN/email, or explicit `ONEDRIVE_DRIVE_ID`), `ONEDRIVE_FOLDER`

## Step 3: Build and install on the VPS

1. Build the Linux binary (skip if using the prebuilt `auto-backup`):
   ```bash
   make build
   ```
2. Copy `auto-backup` and `.env.example` to the VPS, then run preflight and install:
   ```bash
   chmod +x auto-backup
   sudo ./auto-backup install --dry-run   # check only, makes no changes
   sudo ./auto-backup install             # creates user, dirs, log, units, and enables timer
   ```
   `install` creates:
   - system user `backup_user`
   - `/opt/auto-backup/{auto-backup,dumps,.env,.install-manifest}`
   - `/var/log/auto-backup.log`
   - `/etc/systemd/system/auto-backup.{service,timer}` (runs every 4 hours)
3. Edit `/opt/auto-backup/.env` (keep mode `600`, copied from [.env.example](.env.example)) with only these 4 bootstrap keys:
   ```dotenv
   GSHEET_SYNC_URL=https://script.google.com/macros/s/<DEPLOYMENT_ID>/exec
   GSHEET_CLIENT_ID=vps-app-prod
   GSHEET_SYNC_TOKEN=<generated-token>
   GSHEET_WORKSHEET=project-a
   ```
   > Any `POSTGRES_*`, `PG_*`, `MYSQL_*`, `MONGO_*`, `NGINX_*`, `BACKUP_PROJECT_NAME`, or `BACKUP_FILE_NAME` key put in local `.env` is ignored with a `WARNING`. Put them in the Google Sheet tab.

## Step 4: Verify

```bash
# 1. Test Google Sheet sync
sudo -u backup_user /opt/auto-backup/auto-backup sync --list
sudo -u backup_user /opt/auto-backup/auto-backup sync --dry-run
sudo -u backup_user /opt/auto-backup/auto-backup sync

# 2. Test Discord / Telegram notifications (if enabled in the Sheet)
sudo -u backup_user /opt/auto-backup/auto-backup test-notify

# 3. Run one backup cycle manually
sudo -u backup_user /opt/auto-backup/auto-backup run

# 4. Check timer and logs
systemctl status auto-backup.timer
systemctl list-timers auto-backup.timer
tail -f /var/log/auto-backup.log
```

## Configuration reference (Google Sheet tab)

### Backup sources

| Source | Enable flag | Key settings | Archive pattern |
|---|---|---|---|
| PostgreSQL | `POSTGRES_ENABLED` (default: `true` if `POSTGRES_DATABASE` is set) | `POSTGRES_HOST`, `POSTGRES_PORT`, `POSTGRES_USER`, `POSTGRES_PASS`, `POSTGRES_DATABASE`, `PG_DUMP_BIN` | `<base>_<hhmmAM/PM>_<dd>_<mm>_<yyyy>.sql.gz` |
| MySQL / MariaDB | `MYSQL_ENABLED=true` | `MYSQL_HOST`, `MYSQL_PORT`, `MYSQL_USER`, `MYSQL_PASS`, `MYSQL_DATABASE`, `MYSQL_DUMP_BIN` | `<base>_mysql_<hhmmAM/PM>_<dd>_<mm>_<yyyy>.sql.gz` |
| MongoDB | `MONGO_ENABLED=true` | `MONGO_URI` or `MONGO_HOST`/`MONGO_PORT`/`MONGO_USER`/`MONGO_PASS`/`MONGO_AUTH_DB`, `MONGO_DATABASE` (empty = all DBs), `MONGO_DUMP_BIN` | `<base>_mongo_<hhmmAM/PM>_<dd>_<mm>_<yyyy>.archive.gz` |
| nginx | `NGINX_ENABLED=true` | `NGINX_CONFIG_DIR` (default `/etc/nginx`), `NGINX_EXCLUDE` (optional comma-separated globs) | `<base>_nginx_<hhmmAM/PM>_<dd>_<mm>_<yyyy>.tar.gz` |

- **Base name fallback**: `BACKUP_PROJECT_NAME` (defaults to the worksheet tab name during `sync`) → `BACKUP_FILE_NAME` → `POSTGRES_DATABASE` → `MYSQL_DATABASE` → `MONGO_DATABASE` → `backup`. Unsafe characters are replaced with `_`.
- **nginx SSL exclusion**: dirs named `ssl`, `certs`, `private`, `letsencrypt` and files/symlinks ending in `.key`, `.pem`, `.crt`, `.cer`, `.csr`, `.p12`, `.pfx`, `.der`, `.jks` are always skipped. Unreadable non-SSL files log a `WARNING` and are skipped.
- **Credentials safety**: MySQL uses a temp `--defaults-extra-file` (`600`) and MongoDB uses a temp `--config` YAML (`600`), both deleted after the dump.
- **Retention**: `RETENTION_HOURS` controls local dump pruning in `BACKUP_DIR` (default `/opt/auto-backup/dumps`, `24` hours in code; `168` recommended in the `Code.gs` server template).
- **Targets & failures**:
  - `SHAREPOINT_ENABLED` defaults to `true` and `ONEDRIVE_ENABLED` defaults to `false` in Go if the keys are omitted. Note that new tabs created via `Code.gs` (**Auto-Backup → Tạo tab server mới**) pre-check `ONEDRIVE_ENABLED` and leave `SHAREPOINT_ENABLED` unchecked — verify both checkboxes in your tab before running.
  - If Google Sheet sync fails during `run` and `.env.cache` exists, it logs a `WARNING` and reuses the cache.
  - If a source dump or SharePoint upload fails, remaining sources still run and the command exits non-zero. A failed OneDrive upload logs a `WARNING` and does not fail the cycle.

### Notifications (Discord & Telegram)

When enabled in the Google Sheet tab, `auto-backup run` sends one summary notification at the end of each backup cycle containing the backup status (success or error details), backup timestamp and duration, generated `BACKUP_FILE_NAME` list with sizes, and server IP (`SERVER_IP` from the Sheet, or auto-detected VPS interface IP when blank). Notification delivery errors log a `WARNING` and never fail a successful backup cycle.

| Channel | Enable flag | Required settings | Setup steps |
|---|---|---|---|
| Discord | `DISCORD_ENABLED=true` | `DISCORD_WEBHOOK_URL` | Discord channel → **Edit Channel → Integrations → Webhooks → New Webhook → Copy Webhook URL** |
| Telegram | `TELEGRAM_ENABLED=true` | `TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID` | Chat `@BotFather` → `/newbot` to get `TELEGRAM_BOT_TOKEN`, create a Telegram Group, add the bot to the group, and put the group ID (e.g. `-1001234567890`) in `TELEGRAM_CHAT_ID` |

## Common commands

```bash
# Run full cycle (sync -> dump -> SharePoint -> OneDrive -> prune)
sudo -u backup_user /opt/auto-backup/auto-backup run

# Dump only selected sources (repeatable or comma-separated)
sudo -u backup_user /opt/auto-backup/auto-backup backup --source mysql --source nginx

# Test uploading a single file
sudo -u backup_user /opt/auto-backup/auto-backup upload-sharepoint /opt/auto-backup/dumps/<file>
sudo -u backup_user /opt/auto-backup/auto-backup upload-onedrive /opt/auto-backup/dumps/<file>

# Send a test notification to enabled Discord / Telegram channels
sudo -u backup_user /opt/auto-backup/auto-backup test-notify
```

### Restore examples

```bash
gunzip -c <file>.sql.gz | psql -U <user> -d <db>
gunzip -c <file>_mysql_*.sql.gz | mysql -u <user> -p <db>
mongorestore --archive=<file>_mongo_*.archive.gz --gzip
tar -xzf <file>_nginx_*.tar.gz -C /tmp/nginx-restore
```

## Uninstall

```bash
sudo /opt/auto-backup/auto-backup uninstall            # remove timer/units (keeps dumps, .env, log)
sudo /opt/auto-backup/auto-backup uninstall --purge    # also remove /opt/auto-backup, log, and backup_user
sudo /opt/auto-backup/auto-backup uninstall --purge -y # skip confirmation prompt
```

Uploaded backups in SharePoint/OneDrive are never deleted.

## Security

- Keep `/opt/auto-backup/.env` and `.env.cache` at mode `600`.
- Revoke any VPS immediately by setting its `status` to `revoked` (or deleting its row) in the `_access` tab.
- Rotate `CLIENT_SECRET` in Entra ID before expiry and update it in the Google Sheet tab.
