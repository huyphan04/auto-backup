#!/usr/bin/env python3
"""
Upload a single file to a SharePoint document library via Microsoft Graph API,
authenticating with an Azure AD App Registration (client credentials flow).

Upload logic (simple/chunked, retry) lives in graph_common.py.

Usage:
    upload_sharepoint.py <path-to-file>
"""

import os
import sys
from pathlib import Path

import requests

from graph_common import GRAPH_ROOT, get_access_token, setup_logger, upload_file

logger = setup_logger("upload_sharepoint")

SHAREPOINT_HOSTNAME = os.environ.get("SHAREPOINT_HOSTNAME", "havasgroupvncom.sharepoint.com")
SITE_PATH = os.environ.get("SHAREPOINT_SITE_PATH", "/sites/BACKUP_PRD")
TARGET_FOLDER = os.environ.get("SHAREPOINT_FOLDER", "HDBANK/PRD")


def get_drive_id(token: str) -> str:
    headers = {"Authorization": f"Bearer {token}"}
    site_url = f"{GRAPH_ROOT}/sites/{SHAREPOINT_HOSTNAME}:{SITE_PATH}"
    resp = requests.get(site_url, headers=headers, timeout=30)
    resp.raise_for_status()
    site_id = resp.json()["id"]

    drive_url = f"{GRAPH_ROOT}/sites/{site_id}/drive"
    resp = requests.get(drive_url, headers=headers, timeout=30)
    resp.raise_for_status()
    return resp.json()["id"]


def main() -> None:
    if len(sys.argv) != 2:
        print("Usage: upload_sharepoint.py <path-to-file>", file=sys.stderr)
        sys.exit(1)

    file_path = Path(sys.argv[1]).resolve()
    if not file_path.exists():
        logger.error("File not found: %s", file_path)
        sys.exit(1)

    remote_path = f"{TARGET_FOLDER.strip('/')}/{file_path.name}"

    try:
        token = get_access_token()
        drive_id = get_drive_id(token)
        result = upload_file(drive_id, remote_path, file_path)
        logger.info(
            "Uploaded %s -> SharePoint %s (%s bytes)",
            file_path.name, remote_path, file_path.stat().st_size,
        )
        print(result.get("webUrl", "uploaded"))
    except Exception as exc:
        logger.error("Upload failed for %s: %s", file_path.name, exc)
        sys.exit(1)


if __name__ == "__main__":
    main()
