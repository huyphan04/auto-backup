# Scorex Backup — PostgreSQL → SharePoint / OneDrive (every 4 hours)

> Current deployment (backup server): OneDrive-only target, set in
> `/opt/auto-backup/.env` (`SHAREPOINT_ENABLED=false`, `ONEDRIVE_ENABLED=true`,
> `ONEDRIVE_USER` + `ONEDRIVE_FOLDER` point at the tenant user's OneDrive).

## Components

| File | Function |
|---|---|
| `scripts/backup_postgres.sh` | Runs `pg_dump` + gzip on the database, stores the dump in `dumps/` named `<BACKUP_PROJECT_NAME>_<hhmmAM/PM>_<dd>_<mm>_<yyyy>.sql.gz`, and prunes local files older than `RETENTION_HOURS` |
| `scripts/graph_common.py` | Shared Microsoft Graph helpers: Azure AD token acquisition, upload (switches to an upload session for files > 4 MB), retry with backoff |
| `scripts/upload_sharepoint.py` | Uploads a file to SharePoint via the Microsoft Graph API |
| `scripts/upload_onedrive.py` | **(new)** Uploads a file to OneDrive via the Microsoft Graph API (business or personal) |
| `scripts/sync_env.py` | Syncs all project config from the configured Google Sheet tab into `.env.cache` (runs automatically on every backup cycle, keeping `.env` minimal) |
| `google-apps-script/Code.gs` | Google Apps Script Web App deployed inside the config Google Sheet (1 tab = 1 project, `KEY \| VALUE`) |
| `google-apps-script/sheet-template.env` | Reference template of all `KEY=VALUE` variables to put on each Google Sheet tab |
| `scripts/run_backup.sh` | Orchestrator: dump → upload to the configured target(s) (SharePoint and/or OneDrive), with logging |
| `.env.example` | Configuration for DB + Azure AD + SharePoint + OneDrive |
| `systemd/auto-backup.service` | Unit that runs `run_backup.sh` as `backup_user` |
| `systemd/auto-backup.timer` | Triggers the service every 4 hours (`OnCalendar=*-*-* 00/4:00:00`) |
| `install.sh` | Full installation: runs the **preflight (dry-run) checks first** and only installs when they all pass; creates the user, directories, **log file with correct permissions before the first run**, copies files, renders the systemd units from the templates, writes `.install-manifest`, and enables the timer. `--dry-run` runs the checks only |
| `uninstall.sh` | Full removal: stops/disables the timer and removes the systemd units; `--purge` also removes the install directory, log file, and `backup_user` |

## Backup file name

Each dump is named `<BACKUP_PROJECT_NAME>_<hhmmAM/PM>_<dd>_<mm>_<yyyy>.sql.gz`
— the project name is synced from Google Sheet (or set directly in
`/opt/auto-backup/.env`), and the backup time is appended automatically:

```
BACKUP_PROJECT_NAME=scorex
→ scorex_0800AM_30_12_2026.sql.gz   (8:00 AM, 30 Dec 2026)
```

- Fallback order when `BACKUP_PROJECT_NAME` is empty or unset: legacy
  `BACKUP_FILE_NAME` → `POSTGRES_DATABASE`.
- Characters outside `A-Z a-z 0-9 . _ -` (spaces, `/`, …) are replaced with
  `_`, so the name is always safe as a filename and in Microsoft Graph
  upload URLs.
- Two runs within the same minute with the same name overwrite each other
  (the timer runs every 4 hours, so this only matters for manual runs).

## Google Sheet Sync (Multi-project `.env`)

All project configuration (PostgreSQL, `PG_DUMP_BIN`, paths, `BACKUP_PROJECT_NAME`,
Azure AD, SharePoint, OneDrive) lives in a **Google Sheet** — the server's
`/opt/auto-backup/.env` only keeps 4 bootstrap keys:

```dotenv
GSHEET_SYNC_URL=https://script.google.com/macros/s/<DEPLOYMENT_ID>/exec
GSHEET_CLIENT_ID=vps-scorex-prod
GSHEET_SYNC_TOKEN=<your-client-token>
GSHEET_WORKSHEET=scorex
```

- **Why `Who has access: Anyone` + `_access` allowlist**: on personal Gmail
  (`@gmail.com`), Google revokes OAuth2 user refresh tokens after 7 days in
  Testing mode, which breaks unattended VPS sync. So the Web App keeps
  `Who has access: Anyone` at Google's transport layer, while `Code.gs`
  enforces strict per-client access control from a system tab named `_access`:
  - **Fail-closed by default**: only a `client_id` whose `status` is exactly
    `approved` and whose token matches `token_hash` (`sha256:<hex>`) can call
    the API.
  - **Instant revocation**: change `status` from `approved` to `revoked` (or
    delete the row) in the Sheet — the VPS is blocked immediately with no
    redeploy required.
  - **Per-project scoping**: `allowed_projects` limits each client to specific
    tab names (comma-separated, e.g. `scorex,billing`, or `*` for all non-`_`
    tabs). System tabs starting with `_` (such as `_access`) are never exposed.
  - **Audit trail**: `last_used_at` (ISO-8601 UTC) is updated automatically on
    every authorized request.
- **`_access` tab columns**:
  `client_id | token_hash | allowed_projects | status | last_used_at | note`
- **Sheet layout**: each **worksheet tab** is one project (tab name = project
  name, e.g. `scorex`), with two columns: **Column A = `KEY`**,
  **Column B = `VALUE`**. Copy the list of keys from
  [google-apps-script/sheet-template.env](google-apps-script/sheet-template.env).
- **If `BACKUP_PROJECT_NAME` is omitted** in a tab, `sync_env.py` automatically
  sets `BACKUP_PROJECT_NAME=<tab name>`.
- **Runtime sync & offline fallback**: every time `run_backup.sh` runs, it
  automatically pulls the latest config from `GSHEET_WORKSHEET` into
  `/opt/auto-backup/.env.cache` (mode `600`). `/opt/auto-backup/.env` is never
  overwritten. If the Google Sheet API is unreachable, `run_backup.sh` logs a
  `WARNING` and falls back to the last `.env.cache`.

### Step 1: Deploy the Apps Script Web App

1. Open your Google Sheet → **Extensions** → **Apps Script**.
2. Paste [google-apps-script/Code.gs](google-apps-script/Code.gs) into `Code.gs` and save.
3. Run `initAccessSheet()` once in Apps Script (or reload the Sheet →
   **Auto-Backup → Init `_access` tab**) to create the `_access` tab with
   headers and status dropdown validation (`approved`, `pending`, `revoked`).
4. Click **Deploy** → **New deployment** (or **Manage deployments → Edit →
   New version**) → **Web app**:
   - **Execute as**: *Me*
   - **Who has access**: *Anyone* (required for unattended VPS requests; access
     is enforced by the `_access` tab)
5. Remove the legacy `SYNC_API_TOKEN` from **Project Settings → Script
   Properties** if it exists.
6. Copy the Web App URL.

### Step 2: Generate a per-client token and approve it in `_access`

Run locally (no `.env` or network required):

```bash
python3 scripts/sync_env.py --generate-token --client-id vps-scorex-prod
```

1. Copy the printed `token_hash` (`sha256:...`) into a new row in the `_access`
   tab with:
   - `client_id`: `vps-scorex-prod`
   - `token_hash`: `sha256:<generated-hex>`
   - `allowed_projects`: `scorex` (or comma-separated tabs, or `*`)
   - `status`: `approved` (set to `pending` or `revoked` to block access)
2. To revoke a VPS later, change its `status` to `revoked` (or delete the row).

### Step 3: Configure the 4 bootstrap keys on the VPS

Put only these 4 lines in `/opt/auto-backup/.env`:

```dotenv
GSHEET_SYNC_URL=https://script.google.com/macros/s/<DEPLOYMENT_ID>/exec
GSHEET_CLIENT_ID=vps-scorex-prod
GSHEET_SYNC_TOKEN=<generated-token>
GSHEET_WORKSHEET=scorex
```

### Step 4: Test `sync_env.py`

```bash
# List all project tabs available in the Google Sheet
sudo -u backup_user python3 /opt/auto-backup/scripts/sync_env.py --list

# Preview masked diff against .env.cache without changing any file
sudo -u backup_user python3 /opt/auto-backup/scripts/sync_env.py --dry-run

# Manually refresh /opt/auto-backup/.env.cache (mode 600)
sudo -u backup_user python3 /opt/auto-backup/scripts/sync_env.py
```

## Entra ID App Registration (Azure AD)

The backup jobs authenticate with the **client credentials flow** (daemon app):
no interactive user sign-in, so the token can be acquired unattended from the
VPS. One registration covers **both SharePoint and OneDrive** — the same app,
the same token.

### Step 1: Create the app registration

1. Open the **Microsoft Entra admin center** (<https://entra.microsoft.com>)
   → **Identity** → **Applications** → **App registrations** → **New registration**.
2. **Name**: e.g. `auto-backup-scorex`.
3. **Supported account types**: *Accounts in this organizational directory
   only (Single tenant)*.
4. **Redirect URI**: **leave it empty** — a Redirect URI is not required for
   the client credentials flow. It only applies to interactive (authorization
   code) flows: web apps, mobile/desktop clients, or tools such as PowerShell
   sign-in. Add one later only if you ever switch to an interactive flow.
5. Click **Register**, then on the **Overview** page note down:
   - **Application (client) ID** → `CLIENT_ID`
   - **Directory (tenant) ID** → `TENANT_ID`

### Step 2: Create a client secret

1. Open **Certificates & secrets** → **Client secrets** → **New client secret**.
2. Set a description (e.g. `auto-backup`) and an expiration (12 or 24 months).
3. Copy the **Value** immediately (not the Secret ID) → `CLIENT_SECRET`.
   The value is only displayed once; if lost, create a new secret.

### Step 3: Grant API permissions

1. Open **API permissions** → **+ Add a permission** → **Microsoft Graph**
   → **API permissions** (not "Microsoft Graph PowerShell" client libraries).
2. Choose the **Application permissions** tab (not Delegated — there is no
   signed-in user) and select **`Files.ReadWrite.All`**.
3. Click **+ Add a permission**.
4. **Grant admin consent**: click *Grant admin consent for <tenant>* so the
   status column shows *Granted* for the whole tenant. Without admin consent
   the token request still succeeds, but every Graph call returns
   `403 Forbidden`.

### Step 4: Map the values into `.env`

| `.env` variable  | Entra ID portal source                |
|------------------|---------------------------------------|
| `TENANT_ID`      | Overview → *Directory (tenant) ID*    |
| `CLIENT_ID`      | Overview → *Application (client) ID*  |
| `CLIENT_SECRET`  | Certificates & secrets → secret *Value* |

> **Notes**
> - `Files.ReadWrite.All` (application) grants read/write access to **all
>   drive items in the tenant**, so the same registration works for the
>   SharePoint document library and any user's OneDrive without extra
>   permissions.
> - A **Redirect URI is only needed** if the registration also serves an
>   interactive flow (e.g. someone signs in via a browser). The backup scripts
>   never redirect, so leave *Redirect URI* blank on registration.
> - Rotate the client secret before its expiration date, then update
>   `CLIENT_SECRET` in `/opt/auto-backup/.env` (see Security notes).

## Installation on the VPS (local_auto)

```bash
# copy this directory to the VPS, e.g. via scp
mkdir backup_db

cd /backup_db
chmod +x install.sh scripts/*.sh
sudo ./install.sh --dry-run   # preflight only — checks everything, changes nothing
sudo ./install.sh             # preflight runs first; installs only if it passes
```

`install.sh` runs a **preflight (dry-run) phase first** — the actual install
only proceeds when every check passes (otherwise it exits before touching
anything). The checks verify: root, source files (`scripts/`, templates,
`.env.example`), systemd availability, `python3` + a `requests` fallback
installer (`pip3`/`apt-get`), `useradd`, `/var/log` writability, the `.env`
state, and that the unit templates render without leftover placeholders.
Use `--dry-run` (`-n`) to run just the checks and print what would be done.

After a passing preflight, `install.sh` performs these steps:

1. Creates the `backup_user` system user (no login shell)
2. Creates `/opt/auto-backup/{scripts,dumps}`
3. **Creates `/var/log/auto-backup.log` and sets ownership for `backup_user` before the service's first run** — the critical step that avoids the `PermissionError` encountered previously
4. Copies `.env.example` → `/opt/auto-backup/.env` (only if no `.env` exists yet)
5. Installs the `requests` Python package
6. Renders `systemd/service.template` and `systemd/timer.template` with the actual values (`__INSTALL_DIR__`, `__SERVICE_USER__`, …) and installs them as `/etc/systemd/system/auto-backup.{service,timer}`
7. Writes `/opt/auto-backup/.install-manifest` (install dir, backup dir, log file, service user, unit names) — the single source of truth used by `uninstall.sh`
8. Installs and enables `auto-backup.timer`

## Post-installation checks

```bash
systemctl status auto-backup.timer
systemctl list-timers auto-backup.timer      # show the next run time
sudo -u backup_user /opt/auto-backup/scripts/run_backup.sh   # run once manually
tail -f /var/log/auto-backup.log
```

## Uninstalling

```bash
sudo ./uninstall.sh           # stop + disable the timer, remove the systemd units
                              # (dumps, .env and the log file are KEPT)
sudo ./uninstall.sh --purge   # additionally remove the install directory
                              # (dumps/scripts/.env), the log file, and backup_user
sudo ./uninstall.sh --purge -y  # skip the confirmation prompt
```

How it finds what to remove — nothing is hard-coded:

1. `.install-manifest` files under `/opt/*/` (written by `install.sh`), or
2. if no manifest exists, a scan of `/etc/systemd/system/*.service` for units
   whose `ExecStart` ends with `scripts/run_backup.sh` — the install dir,
   service user, and log file are derived from the unit and its `.env`.

Notes:

- Dumps already uploaded to SharePoint/OneDrive are **not** affected.
- The `requests` Python package is left installed (shared system dependency).
- Extra instances (e.g. a DEV unit pair) are discovered and removed the same
  way; a service user shared by several installations is deleted only once.
- Running it a second time is safe — it reports "nothing to uninstall".

## Optional second copy to OneDrive

On every backup run, the dump is uploaded to SharePoint (primary target), and
if `ONEDRIVE_ENABLED=true` an additional copy is uploaded to the **OneDrive
for Business of a user in the Microsoft 365 tenant**.
It uses **the same Azure AD App Registration** as SharePoint (see the
[Entra ID App Registration](#entra-id-app-registration-azure-ad) section) —
the app only needs the `Files.ReadWrite.All` application permission (already
granted if the SharePoint upload works).

Configuration in `/opt/auto-backup/.env`:

```
ONEDRIVE_ENABLED=true
# Email/UPN of the user who owns the OneDrive in the tenant
ONEDRIVE_USER=backup@comvn.com
# Target folder on OneDrive (created automatically if it does not exist)
ONEDRIVE_FOLDER=AutoBackup
```

Drive resolution order:

1. `ONEDRIVE_DRIVE_ID` is set → use that drive directly (skips the lookup)
2. Otherwise → `GET /users/{ONEDRIVE_USER}/drive` (the user's OneDrive in the tenant)

Test with any single file:

```bash
sudo -u backup_user python3 /opt/auto-backup/scripts/upload_onedrive.py /opt/auto-backup/dumps/<file>.sql.gz
```

**Failure behavior:** a failed OneDrive upload does **not** fail the whole
cycle (it only logs a `WARNING`), because the SharePoint copy is the primary
one, and the dump remains locally for `RETENTION_HOURS` to allow a retry.

> The OneDrive owner must be a **licensed user** in the tenant (with OneDrive
> for Business). If the `/users/{email}/drive` call returns an error, check
> whether the user has signed into OneDrive at least once, or fetch the drive
> id via Graph Explorer
> (`GET https://graph.microsoft.com/v1.0/users('{email}')/drive`) and set
> `ONEDRIVE_DRIVE_ID` explicitly.

## Switching to a DEV environment

If you need a separate backup job for DEV, create an additional `.env` with:

```
SHAREPOINT_FOLDER=<Folder_backup_sharepoint)
POSTGRES_DATABASE=<db name>
```

and a dedicated service/timer pair (rename them and point `ExecStart` to the
DEV configuration directory).

## Security notes

The sensitive values (DB password, Azure AD client secret, SSH/SharePoint
passwords) are pasted directly into the `.env` file for deployment
convenience. Since these values have appeared in conversations, consider
rotating the client secret and related passwords after deployment, and keep
`.env` at mode `600` (the install script sets this automatically).
