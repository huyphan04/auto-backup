/**
 * Google Apps Script Web App — Auto-Backup .env Sync API (Per-Client Allowlist)
 *
 * Sheet layout:
 *   - Tab "_access": client allowlist & approval table (system tab, never exposed via API).
 *     Columns: client_id | token_hash | allowed_projects | status | last_used_at | note
 *       - client_id:        Unique identifier for each VPS / client (e.g. "vps-scorex-prod").
 *       - token_hash:       SHA-256 hash formatted as "sha256:<64-lowercase-hex>".
 *       - allowed_projects: Comma-separated tab names (e.g. "scorex,billing"), or "*" for all non-"_" tabs.
 *       - status:           Only "approved" is permitted (anything else like "pending" or "revoked" is denied).
 *       - last_used_at:     Auto-updated ISO-8601 UTC timestamp on each authorized request.
 *       - note:             Optional free-text description.
 *   - Each project tab represents one backup project (tab name = project name, e.g. "scorex").
 *     Column A = KEY, Column B = VALUE.
 *     Blank rows, comment rows starting with "#", and a header row where KEY is "KEY" are ignored.
 *
 * Setup:
 *   1. Open your Google Sheet -> Extensions -> Apps Script.
 *   2. Paste this file as Code.gs and save.
 *   3. Run initAccessSheet() once (or reload the Sheet -> Auto-Backup -> Init _access tab).
 *   4. Generate a token pair locally:
 *        python3 scripts/sync_env.py --generate-token --client-id vps-scorex-prod
 *      Add a row in "_access" with the printed token_hash, allowed_projects, and status = approved.
 *   5. Deploy -> Manage deployments -> Edit -> New version (or New deployment -> Web app):
 *        - Execute as: Me
 *        - Who has access: Anyone  (required for unattended VPS requests; access is enforced by "_access")
 *   6. Remove the legacy SYNC_API_TOKEN from Project Settings -> Script Properties if present.
 *   7. Put GSHEET_SYNC_URL, GSHEET_CLIENT_ID, GSHEET_SYNC_TOKEN, and GSHEET_WORKSHEET
 *      in /opt/auto-backup/.env on your VPS.
 */

const ACCESS_SHEET_NAME = '_access';
const SYSTEM_TAB_PREFIX = '_';
const TOKEN_HASH_PREFIX = 'sha256:';
const ACCESS_HEADERS = [
  'client_id',
  'token_hash',
  'allowed_projects',
  'status',
  'last_used_at',
  'note',
];

function jsonResponse_(payload) {
  return ContentService
    .createTextOutput(JSON.stringify(payload))
    .setMimeType(ContentService.MimeType.JSON);
}

function sha256Hex_(input) {
  const bytes = Utilities.computeDigest(
    Utilities.DigestAlgorithm.SHA_256,
    input,
    Utilities.Charset.UTF_8
  );
  let hex = '';
  for (let i = 0; i < bytes.length; i++) {
    const b = (bytes[i] + 256) % 256;
    hex += (b < 16 ? '0' : '') + b.toString(16);
  }
  return hex;
}

function constantTimeEquals_(a, b) {
  if (typeof a !== 'string' || typeof b !== 'string' || a.length !== b.length) {
    return false;
  }
  let diff = 0;
  for (let i = 0; i < a.length; i++) {
    diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
  }
  return diff === 0;
}

function parseAllowedProjects_(raw) {
  if (raw === undefined || raw === null) {
    return [];
  }
  return String(raw)
    .split(',')
    .map(function (item) { return item.trim(); })
    .filter(function (item) { return item.length > 0; });
}

function isProjectAllowed_(allowedList, projectName) {
  if (!projectName || projectName.indexOf(SYSTEM_TAB_PREFIX) === 0) {
    return false;
  }
  if (!Array.isArray(allowedList) || allowedList.length === 0) {
    return false;
  }
  for (let i = 0; i < allowedList.length; i++) {
    if (allowedList[i] === '*' || allowedList[i] === projectName) {
      return true;
    }
  }
  return false;
}

function findHeaderIndex_(headerRow, columnName) {
  const target = columnName.toLowerCase();
  for (let i = 0; i < headerRow.length; i++) {
    const cell = headerRow[i] === undefined || headerRow[i] === null ? '' : String(headerRow[i]).trim().toLowerCase();
    if (cell === target) {
      return i;
    }
  }
  return -1;
}

function authenticateClient_(spreadsheet, clientId, token) {
  if (!clientId || !token) {
    return { ok: false };
  }

  const accessSheet = spreadsheet.getSheetByName(ACCESS_SHEET_NAME);
  if (!accessSheet) {
    return { ok: false };
  }

  const values = accessSheet.getDataRange().getValues();
  if (!values || values.length < 2) {
    return { ok: false };
  }

  const header = values[0];
  const clientIdCol = findHeaderIndex_(header, 'client_id');
  const tokenHashCol = findHeaderIndex_(header, 'token_hash');
  const allowedProjectsCol = findHeaderIndex_(header, 'allowed_projects');
  const statusCol = findHeaderIndex_(header, 'status');
  const lastUsedCol = findHeaderIndex_(header, 'last_used_at');

  if (clientIdCol < 0 || tokenHashCol < 0 || allowedProjectsCol < 0 || statusCol < 0) {
    return { ok: false };
  }

  const computedHash = TOKEN_HASH_PREFIX + sha256Hex_(token);

  for (let i = 1; i < values.length; i++) {
    const row = values[i];
    const rowClientId = row[clientIdCol] === undefined || row[clientIdCol] === null
      ? ''
      : String(row[clientIdCol]).trim();
    if (!rowClientId || rowClientId !== clientId) {
      continue;
    }

    const rowStatus = row[statusCol] === undefined || row[statusCol] === null
      ? ''
      : String(row[statusCol]).trim().toLowerCase();
    if (rowStatus !== 'approved') {
      return { ok: false };
    }

    const storedHash = row[tokenHashCol] === undefined || row[tokenHashCol] === null
      ? ''
      : String(row[tokenHashCol]).trim().toLowerCase();
    if (
      storedHash.indexOf(TOKEN_HASH_PREFIX) !== 0 ||
      storedHash.length !== TOKEN_HASH_PREFIX.length + 64 ||
      !constantTimeEquals_(computedHash, storedHash)
    ) {
      return { ok: false };
    }

    return {
      ok: true,
      clientId: rowClientId,
      allowedProjects: parseAllowedProjects_(row[allowedProjectsCol]),
      accessSheet: accessSheet,
      rowIndex: i + 1,
      lastUsedCol: lastUsedCol >= 0 ? lastUsedCol + 1 : -1,
    };
  }

  return { ok: false };
}

function touchLastUsed_(auth) {
  if (!auth || !auth.accessSheet || auth.rowIndex < 2 || auth.lastUsedCol < 1) {
    return;
  }
  try {
    auth.accessSheet
      .getRange(auth.rowIndex, auth.lastUsedCol)
      .setValue(new Date().toISOString());
  } catch (err) {
    // Best-effort audit timestamp; do not fail config sync on write error.
  }
}

function readProjectEnv_(sheet) {
  const values = sheet.getDataRange().getValues();
  const env = {};

  for (let i = 0; i < values.length; i++) {
    const row = values[i];
    const rawKey = row[0] === undefined || row[0] === null ? '' : String(row[0]).trim();
    if (!rawKey || rawKey.startsWith('#')) {
      continue;
    }
    if (i === 0 && rawKey.toUpperCase() === 'KEY') {
      continue;
    }
    const rawValue = row[1] === undefined || row[1] === null ? '' : String(row[1]).trim();
    env[rawKey] = rawValue;
  }

  return env;
}

function doGet() {
  return jsonResponse_({ ok: false, error: 'Forbidden' });
}

function doPost(e) {
  try {
    if (!e || !e.postData || !e.postData.contents) {
      return jsonResponse_({ ok: false, error: 'Missing JSON request body' });
    }

    let body;
    try {
      body = JSON.parse(e.postData.contents);
    } catch (err) {
      return jsonResponse_({ ok: false, error: 'Invalid JSON request body' });
    }

    const clientId = typeof body.client_id === 'string' ? body.client_id.trim() : '';
    const token = typeof body.token === 'string' ? body.token.trim() : '';
    const spreadsheet = SpreadsheetApp.getActiveSpreadsheet();

    const auth = authenticateClient_(spreadsheet, clientId, token);
    if (!auth.ok) {
      return jsonResponse_({ ok: false, error: 'Unauthorized: access denied' });
    }

    const action = typeof body.action === 'string' ? body.action.trim().toLowerCase() : 'get';

    if (action === 'list') {
      const projects = spreadsheet
        .getSheets()
        .map(function (s) { return s.getName(); })
        .filter(function (name) { return isProjectAllowed_(auth.allowedProjects, name); });
      touchLastUsed_(auth);
      return jsonResponse_({ ok: true, projects: projects });
    }

    if (action === 'get') {
      const project = typeof body.project === 'string' ? body.project.trim() : '';
      if (!project) {
        return jsonResponse_({ ok: false, error: 'Missing required field: project' });
      }
      if (!isProjectAllowed_(auth.allowedProjects, project)) {
        return jsonResponse_({ ok: false, error: 'Forbidden: project not allowed for this client' });
      }
      const sheet = spreadsheet.getSheetByName(project);
      if (!sheet) {
        return jsonResponse_({ ok: false, error: 'Project tab not found: ' + project });
      }
      const env = readProjectEnv_(sheet);
      touchLastUsed_(auth);
      return jsonResponse_({ ok: true, project: project, env: env });
    }

    return jsonResponse_({ ok: false, error: 'Unsupported action: ' + action });
  } catch (err) {
    return jsonResponse_({ ok: false, error: String(err && err.message ? err.message : err) });
  }
}

function onOpen() {
  SpreadsheetApp.getUi()
    .createMenu('Auto-Backup')
    .addItem('Init _access tab', 'initAccessSheet')
    .addToUi();
}

function initAccessSheet() {
  const spreadsheet = SpreadsheetApp.getActiveSpreadsheet();
  let sheet = spreadsheet.getSheetByName(ACCESS_SHEET_NAME);
  if (!sheet) {
    sheet = spreadsheet.insertSheet(ACCESS_SHEET_NAME);
  }

  sheet.getRange(1, 1, 1, ACCESS_HEADERS.length).setValues([ACCESS_HEADERS]);
  sheet.setFrozenRows(1);

  const statusCol = ACCESS_HEADERS.indexOf('status') + 1;
  const maxRows = Math.max(sheet.getMaxRows() - 1, 1);
  const statusRule = SpreadsheetApp.newDataValidation()
    .requireValueInList(['approved', 'pending', 'revoked'], true)
    .setAllowInvalid(false)
    .build();
  sheet.getRange(2, statusCol, maxRows, 1).setDataValidation(statusRule);
}
