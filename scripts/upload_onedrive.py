#!/usr/bin/env python3
"""
Upload a single file to a user's OneDrive (OneDrive for Business, within the
Microsoft 365 tenant) via Microsoft Graph API, authenticating with an Azure AD
App Registration (client credentials flow) - the same registration used for
the SharePoint upload.

Drive resolution order:
  1. ONEDRIVE_DRIVE_ID  - explicit drive id, used as-is (skips lookup)
  2. ONEDRIVE_USER      - email/UPN of the tenant user -> GET /users/{user}/drive

Required Graph application permission: Files.ReadWrite.All
(same as SharePoint; admin consent already granted if SharePoint works).

Usage:
    upload_onedrive.py <path-to-file>
"""

import os
import sys
from pathlib import Path

import requests

from graph_common import GRAPH_ROOT, get_access_token, setup_logger, upload_file

logger = setup_logger("upload_onedrive")

ONEDRIVE_USER = os.environ.get("ONEDRIVE_USER", "").strip()
ONEDRIVE_DRIVE_ID = os.environ.get("ONEDRIVE_DRIVE_ID", "").strip()
TARGET_FOLDER = os.environ.get("ONEDRIVE_FOLDER", "AutoBackup").strip("/")


def resolve_drive_id(token: str) -> str:
    """Resolve the OneDrive drive id of the configured tenant user."""
    if ONEDRIVE_DRIVE_ID:
        return ONEDRIVE_DRIVE_ID

    if not ONEDRIVE_USER:
        raise RuntimeError(
            "ONEDRIVE_USER (email/UPN of the tenant user) is required, "
            "or set ONEDRIVE_DRIVE_ID explicitly"
        )

    headers = {"Authorization": f"Bearer {token}"}
    url = f"{GRAPH_ROOT}/users/{ONEDRIVE_USER}/drive"
    resp = requests.get(url, headers=headers, timeout=30)
    resp.raise_for_status()
    return resp.json()["id"]


def main() -> None:
    if len(sys.argv) != 2:
        print("Usage: upload_onedrive.py <path-to-file>", file=sys.stderr)
        sys.exit(1)

    file_path = Path(sys.argv[1]).resolve()
    if not file_path.exists():
        logger.error("File not found: %s", file_path)
        sys.exit(1)

    remote_path = f"{TARGET_FOLDER}/{file_path.name}" if TARGET_FOLDER else file_path.name

    try:
        token = get_access_token()
        drive_id = resolve_drive_id(token)
        logger.info("Resolved OneDrive drive %s for user '%s'", drive_id, ONEDRIVE_USER or ONEDRIVE_DRIVE_ID)
        result = upload_file(drive_id, remote_path, file_path)
        logger.info(
            "Uploaded %s -> OneDrive %s (%s bytes)",
            file_path.name, remote_path, file_path.stat().st_size,
        )
        print(result.get("webUrl", "uploaded"))
    except Exception as exc:
        logger.error("OneDrive upload failed for %s: %s", file_path.name, exc)
        sys.exit(1)


if __name__ == "__main__":
    main()
