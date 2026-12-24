#!/usr/bin/env python3
"""
Upload a single file to a SharePoint document library via the Microsoft
Graph API, authenticating with an Azure AD App Registration (client
credentials flow).

Upload logic (simple/chunked upload, retry with backoff) lives in
graph_common.py.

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
    """Resolve the default document library drive id of the configured site.

    Steps:
      1. GET the site by hostname:path (e.g. CONTOSO.sharepoint.com:/sites/X)
         and read its site id.
      2. GET the site's default drive and return its drive id.
    """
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
    """Entry point: upload one file to the configured SharePoint folder.

    Steps:
      1. Validate the CLI argument and that the source file exists.
      2. Build the remote path as <SHAREPOINT_FOLDER>/<file name>.
      3. Acquire an access token and resolve the target drive id.
      4. Upload via graph_common.upload_file() (size-based strategy
         selection and retry are handled there).
      5. Print the file's webUrl on success; log and exit 1 on failure.
    """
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
