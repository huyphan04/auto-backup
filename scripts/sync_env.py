#!/usr/bin/env python3
"""
Synchronize a project's configuration from a multi-tab Google Sheet
(via a Google Apps Script Web App) into a local cache file (.env.cache).

The server's .env file stays minimal and untouched, holding only:
    GSHEET_SYNC_URL=...
    GSHEET_CLIENT_ID=...
    GSHEET_SYNC_TOKEN=...
    GSHEET_WORKSHEET=<tab name>

Each worksheet tab in the Google Sheet represents one project
(tab name = project name, Column A = KEY, Column B = VALUE).

Usage:
    sync_env.py --generate-token --client-id vps-scorex-prod
    sync_env.py --list
    sync_env.py --dry-run
    sync_env.py
    sync_env.py --worksheet scorex --output /opt/auto-backup/.env.cache
"""

import argparse
import hashlib
import os
import re
import secrets
import shutil
import sys
from pathlib import Path
from typing import Dict, List, Optional, Tuple

SCRIPT_DIR = Path(__file__).resolve().parent
DEFAULT_ENV_FILE = SCRIPT_DIR.parent / ".env"
DEFAULT_CACHE_FILE = SCRIPT_DIR.parent / ".env.cache"

KEY_PATTERN = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*$")
SENSITIVE_KEY_TOKENS = ("PASS", "SECRET", "TOKEN", "KEY")
SHELL_SPECIAL_CHARS = set(" \t$`\"';&|#*?()<>\\")


def unquote_env_value(value: str) -> str:
    """Strip matching single or double quotes from a .env value."""
    if len(value) >= 2 and value[0] == "'" and value[-1] == "'":
        return value[1:-1].replace("'\\''", "'")
    if len(value) >= 2 and value[0] == '"' and value[-1] == '"':
        return value[1:-1]
    return value


def format_env_value(value: str) -> str:
    """Safely format a value for bash `source` and graph_common.load_env."""
    if any(ch in value for ch in SHELL_SPECIAL_CHARS):
        escaped = value.replace("'", "'\\''")
        return f"'{escaped}'"
    return value


def is_sensitive_key(key: str) -> bool:
    upper = key.upper()
    return any(token in upper for token in SENSITIVE_KEY_TOKENS)


def mask_value(key: str, value: str) -> str:
    if is_sensitive_key(key):
        return "***" if value else ""
    return value


def parse_env_file(path: Path) -> Dict[str, str]:
    """Read KEY=VALUE pairs from an existing .env / .env.cache file."""
    data: Dict[str, str] = {}
    if not path.exists():
        return data
    for line in path.read_text(encoding="utf-8").splitlines():
        stripped = line.strip()
        if not stripped or stripped.startswith("#") or "=" not in stripped:
            continue
        key, _, value = stripped.partition("=")
        data[key.strip()] = unquote_env_value(value.strip())
    return data


def validate_env_entries(raw_env: Dict[str, object]) -> Dict[str, str]:
    """Validate keys and values received from the Google Sheet API."""
    cleaned: Dict[str, str] = {}
    for raw_key, raw_value in raw_env.items():
        key = str(raw_key).strip()
        if not KEY_PATTERN.match(key):
            raise ValueError(f"Invalid environment variable key: {key!r}")
        value = "" if raw_value is None else str(raw_value).strip()
        if "\n" in value or "\r" in value or "\x00" in value:
            raise ValueError(f"Invalid control character in value for key {key!r}")
        cleaned[key] = value
    return cleaned


def generate_client_token() -> Tuple[str, str]:
    """Generate a random client token and its sha256:<hex> hash for _access."""
    token = secrets.token_hex(32)
    digest = hashlib.sha256(token.encode("utf-8")).hexdigest()
    return token, f"sha256:{digest}"


def fetch_apps_script(
    url: str,
    client_id: str,
    token: str,
    payload: dict,
    timeout: int = 30,
) -> dict:
    """Send a JSON POST request to the Apps Script Web App and validate the response."""
    import requests

    request_body = {"client_id": client_id, "token": token, **payload}
    resp = requests.post(url, json=request_body, timeout=timeout)
    resp.raise_for_status()
    try:
        data = resp.json()
    except ValueError as exc:
        raise RuntimeError(
            "Apps Script response was not valid JSON "
            "(check Web App URL and deployment settings)"
        ) from exc
    if not isinstance(data, dict) or not data.get("ok"):
        error_msg = data.get("error", "Unknown error") if isinstance(data, dict) else "Invalid response"
        raise RuntimeError(f"Google Sheet sync failed: {error_msg}")
    return data


def resolve_worksheet(args: argparse.Namespace, bootstrap_env: Dict[str, str]) -> str:
    """Resolve the target worksheet tab name from CLI flags, env, or .env."""
    for candidate in (
        args.worksheet,
        os.environ.get("GSHEET_WORKSHEET"),
        bootstrap_env.get("GSHEET_WORKSHEET"),
    ):
        if candidate and candidate.strip():
            return candidate.strip()

    # Accept the common typo GSJEET_WORKSHEET with a warning.
    for typo_candidate in (
        os.environ.get("GSJEET_WORKSHEET"),
        bootstrap_env.get("GSJEET_WORKSHEET"),
    ):
        if typo_candidate and typo_candidate.strip():
            print(
                "Warning: GSJEET_WORKSHEET is deprecated; please rename it to GSHEET_WORKSHEET in .env.",
                file=sys.stderr,
            )
            return typo_candidate.strip()

    return ""


def build_cache_env(remote_env: Dict[str, str], worksheet: str) -> Dict[str, str]:
    """Build the .env.cache mapping, defaulting BACKUP_PROJECT_NAME to worksheet."""
    merged: Dict[str, str] = dict(remote_env)
    if not merged.get("BACKUP_PROJECT_NAME"):
        merged["BACKUP_PROJECT_NAME"] = worksheet
    return merged


def compute_diff(
    old_env: Dict[str, str],
    new_env: Dict[str, str],
) -> Tuple[List[str], List[str], List[str]]:
    """Return sorted lists of (added, updated, removed) keys."""
    added = sorted(k for k in new_env if k not in old_env)
    updated = sorted(k for k in new_env if k in old_env and old_env[k] != new_env[k])
    removed = sorted(k for k in old_env if k not in new_env)
    return added, updated, removed


def render_env_content(worksheet: str, env_map: Dict[str, str]) -> str:
    """Render a deterministic .env.cache file with safe shell quoting."""
    lines = [
        f"# Auto-generated by scripts/sync_env.py from worksheet: {worksheet}",
        "# Do not commit this file. File permissions should remain 600.",
    ]
    for key, value in env_map.items():
        lines.append(f"{key}={format_env_value(value)}")
    return "\n".join(lines) + "\n"


def atomic_write_env(target_file: Path, content: str, backup: bool = True) -> Optional[Path]:
    """Atomically write content to target_file (mode 0600), optionally creating .bak."""
    target_file.parent.mkdir(parents=True, exist_ok=True)
    backup_path: Optional[Path] = None

    if backup and target_file.exists():
        backup_path = target_file.with_name(target_file.name + ".bak")
        shutil.copy2(target_file, backup_path)
        os.chmod(backup_path, 0o600)

    tmp_path = target_file.with_name(target_file.name + ".tmp")
    fd = os.open(str(tmp_path), os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    try:
        with os.fdopen(fd, "w", encoding="utf-8", newline="\n") as f:
            f.write(content)
    except Exception:
        if tmp_path.exists():
            tmp_path.unlink()
        raise

    os.chmod(tmp_path, 0o600)
    os.replace(tmp_path, target_file)
    return backup_path


def print_diff_summary(
    worksheet: str,
    old_env: Dict[str, str],
    new_env: Dict[str, str],
    dry_run: bool,
) -> None:
    """Print a secret-safe summary of changes between old and new cache."""
    added, updated, removed = compute_diff(old_env, new_env)
    mode = "DRY-RUN" if dry_run else "SYNC"
    print(f"[{mode}] Worksheet: {worksheet} (total keys: {len(new_env)})")

    if not (added or updated or removed):
        print("  No changes detected.")
        return

    for key in added:
        print(f"  + {key}={mask_value(key, new_env[key])}")
    for key in updated:
        print(f"  ~ {key}: {mask_value(key, old_env[key])} -> {mask_value(key, new_env[key])}")
    for key in removed:
        print(f"  - {key}")


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="Sync project configuration from a multi-tab Google Sheet into .env.cache."
    )
    parser.add_argument(
        "--worksheet",
        "--project",
        dest="worksheet",
        help="Worksheet tab name (defaults to GSHEET_WORKSHEET from .env or environment).",
    )
    parser.add_argument(
        "--url",
        help="Google Apps Script Web App URL (defaults to GSHEET_SYNC_URL).",
    )
    parser.add_argument(
        "--client-id",
        dest="client_id",
        help="Client ID registered in the _access tab (defaults to GSHEET_CLIENT_ID).",
    )
    parser.add_argument(
        "--token",
        help="Client token whose sha256 hash is stored in _access (defaults to GSHEET_SYNC_TOKEN).",
    )
    parser.add_argument(
        "--generate-token",
        action="store_true",
        help="Generate a new random token and sha256:<hex> hash for the _access tab (no network).",
    )
    parser.add_argument(
        "--env-file",
        default=str(DEFAULT_ENV_FILE),
        help=f"Bootstrap .env file containing GSHEET_* keys (default: {DEFAULT_ENV_FILE}).",
    )
    parser.add_argument(
        "--output",
        "--cache-file",
        dest="cache_file",
        help=f"Target cache file path (default: <env-dir>/.env.cache).",
    )
    parser.add_argument(
        "--list",
        action="store_true",
        help="List all project tabs available in the Google Sheet.",
    )
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="Fetch and display a masked diff against .env.cache without modifying any file.",
    )
    parser.add_argument(
        "--quiet",
        "-q",
        action="store_true",
        help="Suppress normal stdout output (errors/warnings still go to stderr).",
    )
    return parser


def main(argv: Optional[List[str]] = None) -> int:
    args = build_parser().parse_args(argv)

    if args.generate_token:
        token, token_hash = generate_client_token()
        client_id = (args.client_id or "").strip() or "<your-client-id>"
        print(f"GSHEET_CLIENT_ID={client_id}")
        print(f"GSHEET_SYNC_TOKEN={token}")
        print(f"token_hash={token_hash}")
        print("")
        print("Row to paste into the '_access' tab:")
        print(f"  {client_id}\t{token_hash}\t<allowed_projects>\tapproved\t\t")
        return 0

    env_file = Path(args.env_file).resolve()
    cache_file = (
        Path(args.cache_file).resolve()
        if args.cache_file
        else env_file.parent / ".env.cache"
    )
    bootstrap_env = parse_env_file(env_file)
    existing_cache = parse_env_file(cache_file)

    url = (
        args.url
        or os.environ.get("GSHEET_SYNC_URL")
        or bootstrap_env.get("GSHEET_SYNC_URL")
        or ""
    ).strip()
    client_id = (
        args.client_id
        or os.environ.get("GSHEET_CLIENT_ID")
        or bootstrap_env.get("GSHEET_CLIENT_ID")
        or ""
    ).strip()
    token = (
        args.token
        or os.environ.get("GSHEET_SYNC_TOKEN")
        or bootstrap_env.get("GSHEET_SYNC_TOKEN")
        or ""
    ).strip()

    if not url:
        print("Error: GSHEET_SYNC_URL is required (pass --url or set in .env).", file=sys.stderr)
        return 1
    if not client_id:
        print("Error: GSHEET_CLIENT_ID is required (pass --client-id or set in .env).", file=sys.stderr)
        return 1
    if not token:
        print("Error: GSHEET_SYNC_TOKEN is required (pass --token or set in .env).", file=sys.stderr)
        return 1

    try:
        if args.list:
            data = fetch_apps_script(url, client_id, token, {"action": "list"})
            projects = data.get("projects", [])
            print(f"Available worksheets ({len(projects)}):")
            for name in projects:
                print(f"  - {name}")
            return 0

        worksheet = resolve_worksheet(args, bootstrap_env)
        if not worksheet:
            print(
                "Error: worksheet name is required "
                "(pass --worksheet <name> or set GSHEET_WORKSHEET in .env).",
                file=sys.stderr,
            )
            return 1

        data = fetch_apps_script(url, client_id, token, {"action": "get", "project": worksheet})
        raw_env = data.get("env")
        if not isinstance(raw_env, dict):
            raise RuntimeError("Apps Script response missing 'env' object")

        validated_env = validate_env_entries(raw_env)
        cache_env = build_cache_env(validated_env, worksheet)

        if not args.quiet:
            print_diff_summary(worksheet, existing_cache, cache_env, dry_run=args.dry_run)

        if args.dry_run:
            if not args.quiet:
                print("Dry run complete — no files were modified.")
            return 0

        content = render_env_content(worksheet, cache_env)
        backup_path = atomic_write_env(cache_file, content, backup=True)
        if not args.quiet:
            print(f"Updated {cache_file} (mode 600).")
            if backup_path:
                print(f"Previous cache backed up to {backup_path} (mode 600).")
        return 0
    except Exception as exc:
        print(f"Error: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
