#!/usr/bin/env python3
"""
Shared Microsoft Graph helpers for the auto-backup uploaders.

Provides:
  - minimal .env loader (no external deps beyond requests)
  - Azure AD client-credentials token acquisition
  - file upload via Microsoft Graph: simple upload for files <= 4 MB,
    resumable upload session above that (chunks of 5 MiB)
  - retry with backoff
  - logging to the shared backup log file

Used by upload_sharepoint.py and upload_onedrive.py.
"""

import os
import time
import logging
from pathlib import Path

import requests

SCRIPT_DIR = Path(__file__).resolve().parent
ENV_FILE = SCRIPT_DIR.parent / ".env"

GRAPH_ROOT = "https://graph.microsoft.com/v1.0"
LARGE_FILE_THRESHOLD = 4 * 1024 * 1024   # Graph's simple-upload limit
CHUNK_SIZE = 5 * 1024 * 1024             # must be a multiple of 320 KiB


def load_env(path: Path) -> None:
    """Minimal .env loader (no external deps required)."""
    if not path.exists():
        return
    for line in path.read_text().splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, _, value = line.partition("=")
        os.environ.setdefault(key.strip(), value.strip())


load_env(ENV_FILE)


def setup_logger(name: str) -> logging.Logger:
    """Logger writing to the shared backup log file (stdout fallback)."""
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
    """Azure AD client credentials flow; same token works for
    SharePoint and OneDrive when the app has Files.ReadWrite.All."""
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
    Returns the Graph driveItem JSON of the uploaded file."""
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
