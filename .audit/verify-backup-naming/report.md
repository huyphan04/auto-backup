# Verify report: BACKUP_FILE_NAME naming + 12h timestamp in backup_postgres.sh

Verdict: **PASS**
Type: feature (with regression criteria)
Commit: 1d7483b5730d41f0ff6a86aaa32abc08a20ddcdf (working tree, diff hash 7f4e5064ec00107dbf7218eb4a196b652efc41cd, 12 tracked files modified incl. the change under test)
Verifier: same session that wrote the change (playbook Verify, single agent) — discipline substitutes: criteria frozen before running, negative control on baseline, every claim carries a log.
Environment: Docker Desktop (engine 29.10.2) on Windows, container `abverify` = ubuntu:24.04.5 LTS, PostgreSQL 16.6 (apt), real `pg_dump` over TCP 127.0.0.1, db `scorex_test` (1 table, 1 row), scripts copied to `/opt/auto-backup` (working tree) and `/opt/baseline` (HEAD worktree).

Differences from production:
- Container TZ = UTC; production VPS = Asia/Bangkok. The timestamp uses the machine's local time (`date`), so the format is correct either way; only the displayed hour differs by TZ.
- Uploads disabled in S6 (`SHAREPOINT_ENABLED=false`); no Graph sandbox/credentials available for a live upload test (see "Not verified").
- Baseline worktree needed `sed -i 's/\r$//'` (Windows git checkout produced CRLF; a worktree artifact, not a repo defect — Linux checkout on the VPS is LF).

| # | Criterion | Mandatory | Method | Result | Evidence |
|---|-----------|-----------|--------|--------|----------|
| C1 | `BACKUP_FILE_NAME="ScoreX Dev"` + real pg_dump → `ScoreX_Dev_<hhmmAM/PM>_<dd>_<mm>_<yyyy>.sql.gz`, gzip valid, dump contains row, stdout = path only, timestamp equals container `date` at run time | yes | run `backup_postgres.sh` in container; regex + `gzip -t` + `zcat grep` + compare with `date` | PASS | `01-s1-custom-name.log` → `ScoreX_Dev_1035AM_25_12_2026.sql.gz`, now=`1035AM_25_12_2026` |
| C2 | empty `BACKUP_FILE_NAME` → fallback `<POSTGRES_DATABASE>_<ts>.sql.gz` | yes | run with `BACKUP_FILE_NAME=""`; regex both new and old format | PASS | `02-s2-fallback-empty-name.log` → `scorex_test_1035AM_25_12_2026.sql.gz`, REGEX-MATCH, NOT-OLD-FORMAT |
| C3 | special chars sanitized; resulting name contains only `[A-Za-z0-9._-]` (Graph-URL safe, `/` traversal impossible); garbage-only name → DB fallback; user-typed `.sql.gz` stripped | yes | runs with `Score X/Dev!@#`, `?? ** !!`, `ScoreX_Dev.sql.gz` | PASS | `04-s3-sanitize-rerun.log` → `Score_X_Dev____1036AM_...` CHARS-SAFE; `scorex_test_...` GARBAGE-FALLBACK-OK; `ScoreX_Dev_1036AM_...` EXT-STRIP-OK |
| C4 | retention prune: 2h-old file removed with `RETENTION_HOURS=1`, 30-min-old file kept, fresh dump kept | yes | pre-seeded files with old mtimes, run, list dir + grep prune log | PASS | `05-s4-retention-prune.log` → OLD-2H-REMOVED, mid kept, NEW-KEPT, "Removed old local backup: legacy_20200101.sql.gz" |
| C5 | pg_dump failure (nonexistent db) → exit 1, no `.tmp` leak, ERROR logged | optional | run with `POSTGRES_DATABASE=nonexistent_db` | PASS | `06-s5-dump-failure.log` → exit=1, `(none)` tmp, "ERROR: pg_dump failed" |
| C6 | full `run_backup.sh` cycle (uploads disabled) consumes the new path via stdout contract | optional | run orchestrator, check dump name + cycle log | PASS | `07-s6-run-backup-cycle.log` → ORCHESTRATOR-NAME-OK, CYCLE-LOG-OK |
| C7 | negative control: baseline (HEAD) script with same `BACKUP_FILE_NAME` must FAIL the new regex and match the old 24h format | yes | run `/opt/baseline/scripts/backup_postgres.sh` (HEAD worktree) | PASS | `09-s7-baseline-rerun.log` → `scorex_test_20261225_103713.sql.gz`, NEW-FORMAT-NO-MATCH, OLD-FORMAT-MATCH |

Edge cases checked: name with space; name with `/`, `!`, `@`, `#`; garbage-only name; user-supplied `.sql.gz` extension; missing/empty env var; nonexistent database (failure path); old + recent files under retention; orchestrator consumption; baseline discrimination.

## Blast-radius facts

- **F1 (stdout contract)** — `run_backup.sh` still receives exactly one path line and uploads/validates it. Proven at step 5 (ran it): `07-s6-run-backup-cycle.log`.
- **F2 (retention pattern)** — `find -name "*.sql.gz"` still matches the new names. Proven at step 5: `05-s4-retention-prune.log`.
- **F3 (Graph-URL safety)** — sanitized name contains only `[A-Za-z0-9._-]`, so `/` traversal and URL-breaking chars are impossible. Proven by regex at step 5: `04-s3-sanitize-rerun.log` (CHARS-SAFE). The live Graph upload itself is **not** verified (no sandbox).

## Harness defects found during verify (test-side only, no code change)

- `03-s3-sanitize-special-chars.log`: `[[ == (AM|PM) ]]` glob does not support alternation (needs `=~`/grep). Superseded by `04`.
- `08-s7-baseline-negative-control.log`: baseline worktree checked out CRLF → `bash\r` shebang, exit 127. Fixed by normalization; superseded by `09`.
- S4 log contains one mislabeled assertion (`MID-30MIN-REMOVED (BAD)`): with `RETENTION_HOURS=1` a 30-min-old file is expected to be **kept**, and it was. The label was wrong, the behavior was right.

## Not verified (with reason)

- Live SharePoint/OneDrive upload of a renamed dump — external side effect, no documented sandbox or test mode for Graph in this repo; the playbook forbids ad-hoc fakes. Name-level safety is covered by F3/C3.
- `install.sh` flow on the VPS (preflight + unit rendering) — out of scope; the change touches no install logic.
- systemd timer triggering the renamed flow — same reasoning; `run_backup.sh` cycle (C6) covers the orchestration layer.

## Remaining risks

- Consecutive special characters produce underscore runs (`Score X/Dev!@#` → `Score_X_Dev____`). Cosmetic; per-char substitution is the documented rule.
- Two runs within the same minute with the same name overwrite each other (minute resolution; timer is 2h, only manual double-runs affected). Documented in README.
- Deployment via scp from Windows could carry CRLF into `.sh` files (observed in the worktree artifact). Deploy from a Linux checkout or run `sed -i 's/\r$//' scripts/*.sh`.

## Next steps

1. Deploy: copy `scripts/backup_postgres.sh` to `/opt/auto-backup/scripts/`, add `BACKUP_FILE_NAME=<name>` to `/opt/auto-backup/.env`, run once manually as `backup_user`, check the dump name in `dumps/`.
2. Optional: one live upload to a scratch SharePoint folder with the new name to close the F3 gap end-to-end.
3. Cleanup: `docker rm -f abverify`, `git worktree remove ../ab-baseline` (both kept for now for re-runs).