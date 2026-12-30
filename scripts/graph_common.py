#!/usr/bin/env python3
"""
Shared Microsoft Graph helpers for the auto-backup uploaders
(upload_sharepoint.py, upload_onedrive.py).

Provides:
  1. Minimal .env loader (no external dependencies beyond requests).
  2. Azure AD client-credentials token acquisition.
  3. File upload via Microsoft Graph: simple upload for files <= 4 MB,
     resumable upload session (5 MiB chunks) above that.
  4. Retry with linear backoff.
  5. Logging to the shared backup log file.
"""

import os
import time
import logging
from pathlib import Path

import requests

SCRIPT_DIR = Path(__file__).resolve().parent
ENV_FILE = SCRIPT_DIR.parent / ".env"
CACHE_FILE = SCRIPT_DIR.parent / ".env.cache"

GRAPH_ROOT = "https://graph.microsoft.com/v1.0"
LARGE_FILE_THRESHOLD = 4 * 1024 * 1024   # Graph's simple-upload limit
CHUNK_SIZE = 5 * 1024 * 1024             # must be a multiple of 320 KiB


def _unquote_env_value(value: str) -> str:
    """Strip matching single or double quotes from a .env value."""
    if len(value) >= 2 and value[0] == "'" and value[-1] == "'":
        return value[1:-1].replace("'\\''", "'")
    if len(value) >= 2 and value[0] == '"' and value[-1] == '"':
        return value[1:-1]
    return value


def load_env(path: Path) -> None:
    """Load KEY=VALUE pairs from a .env file into os.environ.

    Steps:
      1. Return immediately if the file does not exist.
      2. Parse every non-empty, non-comment line containing "=".
      3. Strip surrounding single/double quotes (matching bash `source`).
      4. Store each key with os.environ.setdefault() so that real
         environment variables take precedence over file values.
    """
    if not path.exists():
        return
    for line in path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, _, value = line.partition("=")
        os.environ.setdefault(key.strip(), _unquote_env_value(value.strip()))


load_env(CACHE_FILE)
load_env(ENV_FILE)


def setup_logger(name: str) -> logging.Logger:
    """Create a logger that writes to the shared backup log file.

    Steps:
      1. Return the existing logger unchanged if it already has handlers
         (idempotent for repeated imports).
      2. Attach a FileHandler for LOG_FILE; fall back to a stdout
         StreamHandler when the log file is not writable (e.g. running
         as a dev user without /var/log access).
      3. Return the configured logger.
    """
    logger = logging.getLogger(name)
    if logger.handlers:
        return logger
    logger.setLevel(logging.INFO)
    formatter = logging.Formatter(
        "%(asctime)s [upload] %(levelname)s: %(message)s",
        datefmt="%Y-%m-%d %H:%M:%S",
    )
    log_file = os.environ.get("LOG_FILE", "/var/log/auto-backup.log")
    try:
        handler: logging.Handler = logging.FileHandler(log_file)
    except OSError:
        # e.g. running as a dev without /var/log write access
        handler = logging.StreamHandler()
    handler.setFormatter(formatter)
    logger.addHandler(handler)
    return logger


def get_access_token() -> str:
    """Acquire an Azure AD access token via the client credentials flow.

    The same token works for both SharePoint and OneDrive when the app
    registration holds the Files.ReadWrite.All application permission.

    Steps:
      1. Read TENANT_ID, CLIENT_ID and CLIENT_SECRET from the environment.
      2. POST the client credentials grant to the tenant's OAuth v2.0
         token endpoint.
      3. Return the access_token from the response JSON; raise an HTTP
         error on a non-2xx response.
    """
    tenant_id = os.environ["TENANT_ID"]
    client_id = os.environ["CLIENT_ID"]
    client_secret = os.environ["CLIENT_SECRET"]
    url = f"https://login.microsoftonline.com/{tenant_id}/oauth2/v2.0/token"
    data = {
        "client_id": client_id,
        "client_secret": client_secret,
        "scope": "https://graph.microsoft.com/.default",
        "grant_type": "client_credentials",
    }
    resp = requests.post(url, data=data, timeout=30)
    resp.raise_for_status()
    return resp.json()["access_token"]


def _upload_small_file(token: str, drive_id: str, remote_path: str, file_path: Path) -> dict:
    """Upload a file (<= 4 MB) in a single PUT request.

    Steps:
      1. Build the simple-upload URL for the target drive item path.
      2. PUT the raw file bytes with Content-Type application/octet-stream.
      3. Return the driveItem JSON from the response.
    """
    url = f"{GRAPH_ROOT}/drives/{drive_id}/root:/{remote_path}:/content"
    headers = {
        "Authorization": f"Bearer {token}",
        "Content-Type": "application/octet-stream",
    }
    with open(file_path, "rb") as f:
        resp = requests.put(url, headers=headers, data=f, timeout=120)
    resp.raise_for_status()
    return resp.json()


def _upload_large_file(token: str, drive_id: str, remote_path: str, file_path: Path) -> dict:
    """Upload a file (> 4 MB) through a resumable upload session.

    Steps:
      1. Create an upload session for the target remote path
         (conflict behavior: replace) and read back the upload URL.
      2. Send the file in CHUNK_SIZE (5 MiB) chunks, each PUT carrying a
         Content-Range header (bytes start-end/total).
      3. Return the driveItem JSON from the final chunk response.
    """
    session_url = f"{GRAPH_ROOT}/drives/{drive_id}/root:/{remote_path}:/createUploadSession"
    headers = {"Authorization": f"Bearer {token}"}
    resp = requests.post(
        session_url,
        headers=headers,
        json={"item": {"@microsoft.graph.conflictBehavior": "replace"}},
        timeout=30,
    )
    resp.raise_for_status()
    upload_url = resp.json()["uploadUrl"]

    file_size = file_path.stat().st_size
    result = {}
    with open(file_path, "rb") as f:
        start = 0
        while start < file_size:
            chunk = f.read(CHUNK_SIZE)
            end = start + len(chunk) - 1
            chunk_headers = {
                "Content-Length": str(len(chunk)),
                "Content-Range": f"bytes {start}-{end}/{file_size}",
            }
            resp = requests.put(upload_url, headers=chunk_headers, data=chunk, timeout=180)
            resp.raise_for_status()
            start += len(chunk)
            result = resp.json() if resp.content else result
    return result


def upload_file(drive_id: str, remote_path: str, file_path: Path, max_retries: int = 3) -> dict:
    """Upload file_path to the given drive, retrying up to max_retries times.

    Steps:
      1. Acquire a fresh access token on every attempt.
      2. Select the upload strategy by size: resumable upload session
         above the 4 MB threshold, simple upload otherwise.
      3. On a requests error, log a warning and retry with linear
         backoff (5s * attempt number); re-raise the last error when all
         attempts fail.

    Returns:
      The Graph driveItem JSON of the uploaded file.
    """
    logger = logging.getLogger("graph_upload")
    last_error = None
    for attempt in range(1, max_retries + 1):
        try:
            token = get_access_token()
            size = file_path.stat().st_size
            if size > LARGE_FILE_THRESHOLD:
                return _upload_large_file(token, drive_id, remote_path, file_path)
            return _upload_small_file(token, drive_id, remote_path, file_path)
        except requests.RequestException as e:
            last_error = e
            logger.warning("Upload attempt %d/%d failed: %s", attempt, max_retries, e)
            time.sleep(5 * attempt)
    raise last_error
