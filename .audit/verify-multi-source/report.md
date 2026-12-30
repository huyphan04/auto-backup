# Verify report: Multi-source backup (PostgreSQL, MySQL, MongoDB, nginx) + Sheet-only DB config

Verdict: **PASS** (16/16 checks inside runner + MongoDB restore count check = 17/17 PASS)
Environment: Docker Engine 29.10.2 on Windows, containers on isolated network `ab-e2e-net`:
- `postgres:16` (`pg_e2e.items`, 1 row)
- `mariadb:11` (`mysql_e2e.items`, 2 rows; `mysql_restore` target)
- `mongo:7` (`mongo_e2e.items`, 2 docs; `mongo_restore` target)
- `ubuntu:24.04` runner with `postgresql-client`, `mariadb-client`, `nginx`, `python3`, `mongodump`/`mongorestore` copied from `mongo:7`, running Linux binary `auto-backup` (7,434,400 bytes, `CGO_ENABLED=0 GOOS=linux GOARCH=amd64`) as non-root `backup_user`.

| # | Criterion | Result | Evidence |
|---|-----------|--------|----------|
| C1 | All 4 sources enabled → 4 files with expected names, valid gzip, data present, `mongorestore --dryRun` passes | PASS | `scorex_0338PM_30_12_2026.sql.gz`, `scorex_mysql_0338PM_30_12_2026.sql.gz`, `scorex_mongo_0338PM_30_12_2026.archive.gz`, `scorex_nginx_0338PM_30_12_2026.tar.gz` |
| C2 | Restore MySQL and MongoDB archives into new databases and match row/doc counts | PASS | `mysql_restore.items` = 2 rows; `mongo_restore.items` = 2 docs |
| C3 | Wrong MySQL password → remaining 3 dumps still created, exit 1, ERROR logged, no `.tmp` leftover | PASS | Exit code 1; `failtest_*.sql.gz`, `failtest_mongo_*.archive.gz`, `failtest_nginx_*.tar.gz` present; no `_mysql_` or `.tmp` |
| C4 | nginx archive keeps `nginx.conf` & symlinks (`sites-enabled/app.conf -> ../sites-available/app.conf`), excludes SSL dirs/files (`ssl`, `certs`, `private`, `letsencrypt`, `.key`, `.pem`, `.crt`, `.cer`) and `NGINX_EXCLUDE` (`*.bak`), logs summary | PASS | `excluded 6 SSL entries`, `excluded 1 custom entries via NGINX_EXCLUDE`; zero leaked paths in `tar -tzf` |
| C4b | Wrong `MYSQL_PASS` in local `.env` ignored with WARNING; value from Google Sheet HTTP mock used | PASS | `WARNING: key MYSQL_PASS in .env is ignored, declare it in the Google Sheet`; MySQL dump succeeded |
| C5 | Legacy Postgres-only config (no `POSTGRES_ENABLED`) produces single legacy-named file | PASS | `legacy_0338PM_30_12_2026.sql.gz` |
| C6 | Neither MySQL nor MongoDB password appears in dump command argv | PASS | Spy wrappers confirmed `rootpass` and `mongopass` absent from argv |

Not verified (requires live credentials/VPS):
- Live Microsoft Graph upload to SharePoint/OneDrive (`SHAREPOINT_ENABLED=false`, `ONEDRIVE_ENABLED=false` in E2E).
- Production VPS file permissions for `backup_user` on `/etc/nginx` and DB backup user privileges.
