/**
 * Google Apps Script Web App — Auto-Backup .env Sync API (Per-Client Allowlist)
 *
 * Sheet layout:
 *   - Tab "_access": client allowlist & approval table (system tab, never exposed via API).
 *     Columns: client_id | token_hash | allowed_projects | status | last_used_at | note
 *       - client_id:        Unique identifier for each VPS / client (e.g. "vps-app-prod").
 *       - token_hash:       SHA-256 hash formatted as "sha256:<64-lowercase-hex>".
 *       - allowed_projects: Comma-separated tab names (e.g. "project-a,project-b"), or "*" for all non-"_" tabs.
 *       - status:           Only "approved" is permitted (anything else like "pending" or "revoked" is denied).
 *       - last_used_at:     Auto-updated ISO-8601 UTC timestamp on each authorized request.
 *       - note:             Optional free-text description.
 *   - Each server/project tab represents one backup target (tab name = project name, e.g. "vps-app-prod").
 *     Use menu Auto-Backup -> "Tạo tab server mới" to create a pre-filled tab with columns:
 *     KEY | VALUE | MÔ TẢ (flags as checkboxes, nginx enabled by default, SSL always excluded).
 *     Use "Bổ sung biến còn thiếu vào tab hiện tại" to add newly introduced keys without overwriting values.
 *     Blank rows, comment rows starting with "#", column C, and header row "KEY" are ignored by the API.
 *
 * Setup:
 *   1. Open your Google Sheet -> Extensions -> Apps Script.
 *   2. Paste this file as Code.gs and save.
 *   3. Run initAccessSheet() once (or reload the Sheet -> Auto-Backup -> Init _access tab).
 *   4. Generate a token pair locally:
 *        ./auto-backup sync --generate-token --client-id vps-app-prod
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
const SERVER_HEADERS = ['KEY', 'VALUE', 'MÔ TẢ'];

// Single source of truth for keys in each server tab (checked against Go code by template_test.go).
// Section entries use "label" (not "key") so only real env variable keys carry the "key" property.
// kind:
//   - 'section': visual divider row starting with "#" (ignored by API)
//   - 'note':    human-only note field (ignored by Go)
//   - 'flag':    boolean checkbox TRUE/FALSE
//   - 'input':   highlighted yellow; turns red via conditional formatting when its group is enabled and empty
//   - 'default': pre-filled default or optional override
const SERVER_TEMPLATE = [
  { kind: 'section', label: '# --- Server ---' },
  { kind: 'note', key: 'SERVER_NAME', value: '', desc: 'Tên server hiển thị trong thông báo Discord/Telegram (để trống = dùng BACKUP_PROJECT_NAME)' },
  { kind: 'note', key: 'SERVER_IP', value: '', desc: 'IP server hiển thị trong thông báo Discord/Telegram (để trống = tự dò IP nội bộ của VPS)' },

  { kind: 'section', label: '# --- PostgreSQL ---' },
  { kind: 'flag', key: 'POSTGRES_ENABLED', value: false, group: 'postgres', desc: 'Tick để backup PostgreSQL trên server này' },
  { kind: 'default', key: 'POSTGRES_NAME', value: '', group: 'postgres', desc: 'Tên project: đứng đầu tên file backup và là thư mục con trên SharePoint/OneDrive (vd: crm). Để trống = dùng tên DB' },
  { kind: 'default', key: 'POSTGRES_HOST', value: '127.0.0.1', group: 'postgres', desc: 'Host PostgreSQL' },
  { kind: 'default', key: 'POSTGRES_PORT', value: '5432', group: 'postgres', desc: 'Port PostgreSQL' },
  { kind: 'input', key: 'POSTGRES_USER', value: '', group: 'postgres', desc: 'User có quyền pg_dump (bắt buộc khi bật PostgreSQL)' },
  { kind: 'input', key: 'POSTGRES_PASS', value: '', group: 'postgres', desc: 'Mật khẩu PostgreSQL (bắt buộc khi bật PostgreSQL)' },
  { kind: 'input', key: 'POSTGRES_DATABASE', value: '', group: 'postgres', desc: 'Tên DB cần backup: 1 DB, nhiều DB cách nhau dấu phẩy (db1,db2), hoặc * để lấy mọi user DB (cần psql)' },
  { kind: 'default', key: 'PG_DUMP_BIN', value: 'pg_dump', group: 'postgres', desc: 'Đường dẫn binary pg_dump (chạy: which pg_dump)' },

  { kind: 'section', label: '# --- MySQL / MariaDB ---' },
  { kind: 'flag', key: 'MYSQL_ENABLED', value: false, group: 'mysql', desc: 'Tick để backup MySQL/MariaDB trên server này' },
  { kind: 'default', key: 'MYSQL_NAME', value: '', group: 'mysql', desc: 'Tên project: đứng đầu tên file backup và là thư mục con trên SharePoint/OneDrive (vd: shop). Để trống = dùng tên DB' },
  { kind: 'default', key: 'MYSQL_HOST', value: '127.0.0.1', group: 'mysql', desc: 'Host MySQL/MariaDB' },
  { kind: 'default', key: 'MYSQL_PORT', value: '3306', group: 'mysql', desc: 'Port MySQL/MariaDB' },
  { kind: 'input', key: 'MYSQL_USER', value: '', group: 'mysql', desc: 'User có quyền mysqldump (bắt buộc khi bật MySQL)' },
  { kind: 'input', key: 'MYSQL_PASS', value: '', group: 'mysql', desc: 'Mật khẩu MySQL/MariaDB (bắt buộc khi bật MySQL)' },
  { kind: 'input', key: 'MYSQL_DATABASE', value: '', group: 'mysql', desc: 'Tên DB cần backup: 1 DB, nhiều DB cách nhau dấu phẩy (db1,db2), hoặc * để lấy mọi user DB (cần mysql/mariadb)' },
  { kind: 'default', key: 'MYSQL_DUMP_BIN', value: 'mysqldump', group: 'mysql', desc: 'mysqldump hoặc mariadb-dump (chạy: which mysqldump)' },

  { kind: 'section', label: '# --- MongoDB ---' },
  { kind: 'flag', key: 'MONGO_ENABLED', value: false, group: 'mongo', desc: 'Tick để backup MongoDB trên server này' },
  { kind: 'default', key: 'MONGO_NAME', value: '', group: 'mongo', desc: 'Tên project: đứng đầu tên file backup và là thư mục con trên SharePoint/OneDrive (vd: logs). Để trống = dùng tên DB' },
  { kind: 'default', key: 'MONGO_URI', value: '', group: 'mongo', desc: 'Dùng MONGO_URI HOẶC điền các ô host/port/user/pass bên dưới' },
  { kind: 'default', key: 'MONGO_HOST', value: '127.0.0.1', group: 'mongo', desc: 'Host MongoDB (bỏ qua nếu dùng MONGO_URI)' },
  { kind: 'default', key: 'MONGO_PORT', value: '27017', group: 'mongo', desc: 'Port MongoDB (bỏ qua nếu dùng MONGO_URI)' },
  { kind: 'default', key: 'MONGO_USER', value: '', group: 'mongo', desc: 'User MongoDB (để trống nếu không bật auth hoặc dùng MONGO_URI)' },
  { kind: 'default', key: 'MONGO_PASS', value: '', group: 'mongo', desc: 'Mật khẩu MongoDB (để trống nếu không bật auth hoặc dùng MONGO_URI)' },
  { kind: 'default', key: 'MONGO_AUTH_DB', value: 'admin', group: 'mongo', desc: 'Authentication DB của MongoDB (mặc định: admin)' },
  { kind: 'default', key: 'MONGO_DATABASE', value: '', group: 'mongo', desc: 'Để trống = gộp toàn bộ instance vào 1 file; điền db1,db2 hoặc * (cần mongosh) = tách mỗi DB ra 1 file riêng' },
  { kind: 'default', key: 'MONGO_DUMP_BIN', value: 'mongodump', group: 'mongo', desc: 'Đường dẫn binary mongodump (chạy: which mongodump)' },

  { kind: 'section', label: '# --- Nginx (luôn loại bỏ SSL, còn lại backup hết) ---' },
  { kind: 'flag', key: 'NGINX_ENABLED', value: true, group: 'nginx', desc: 'Mặc định bật. SSL (ssl/, certs/, private/, letsencrypt/, *.key, *.pem, *.crt...) luôn bị loại, còn lại backup hết. Bỏ tick nếu server không có nginx.' },
  { kind: 'default', key: 'NGINX_CONFIG_DIR', value: '/etc/nginx', group: 'nginx', desc: 'Thư mục cấu hình nginx' },
  { kind: 'default', key: 'NGINX_EXCLUDE', value: '', group: 'nginx', desc: 'Tùy chọn: glob loại trừ thêm, phân tách bằng dấu phẩy (vd: *.bak,snippets/secret*)' },

  { kind: 'section', label: '# --- Lưu trữ local trên VPS ---' },
  { kind: 'default', key: 'BACKUP_INTERVAL_HOURS', value: '4', desc: 'Chu kỳ backup tự động theo giờ (vd: 4 = 4 giờ/lần, 24 = 24 giờ/lần)' },
  { kind: 'default', key: 'BACKUP_DIR', value: '/opt/auto-backup/dumps', desc: 'Thư mục lưu file backup tạm trên VPS' },
  { kind: 'default', key: 'RETENTION_HOURS', value: '168', desc: 'Số giờ giữ file backup local (168 = 7 ngày)' },
  { kind: 'default', key: 'LOG_FILE', value: '/var/log/auto-backup.log', desc: 'Đường dẫn file log trên VPS' },
  { kind: 'default', key: 'BACKUP_PROJECT_NAME', value: '', desc: 'Prefix tên file backup (để trống = dùng tên tab)' },

  { kind: 'section', label: '# --- Azure AD / Microsoft Graph ---' },
  { kind: 'input', key: 'TENANT_ID', value: '', group: 'azure', desc: 'Directory (tenant) ID trên Microsoft Entra ID' },
  { kind: 'input', key: 'CLIENT_ID', value: '', group: 'azure', desc: 'Application (client) ID trên Microsoft Entra ID' },
  { kind: 'input', key: 'CLIENT_SECRET', value: '', group: 'azure', desc: 'Client secret Value (Files.ReadWrite.All + admin consent)' },

  { kind: 'section', label: '# --- SharePoint ---' },
  { kind: 'flag', key: 'SHAREPOINT_ENABLED', value: false, group: 'sharepoint', desc: 'Tick để upload bản backup lên SharePoint' },
  { kind: 'input', key: 'SHAREPOINT_HOSTNAME', value: '', group: 'sharepoint', desc: 'Ví dụ: tenant.sharepoint.com' },
  { kind: 'input', key: 'SHAREPOINT_SITE_PATH', value: '', group: 'sharepoint', desc: 'Ví dụ: /sites/backup' },
  { kind: 'input', key: 'SHAREPOINT_FOLDER', value: '', group: 'sharepoint', desc: 'Thư mục đích trên SharePoint' },

  { kind: 'section', label: '# --- OneDrive ---' },
  { kind: 'flag', key: 'ONEDRIVE_ENABLED', value: true, group: 'onedrive', desc: 'Tick để upload bản backup lên OneDrive' },
  { kind: 'input', key: 'ONEDRIVE_USER', value: '', group: 'onedrive', desc: 'Email/UPN chủ tài khoản OneDrive (vd: backup@domain.com)' },
  { kind: 'default', key: 'ONEDRIVE_DRIVE_ID', value: '', group: 'onedrive', desc: 'Tùy chọn: Drive ID cố định (nếu điền sẽ bỏ qua bước tra cứu user)' },
  { kind: 'default', key: 'ONEDRIVE_FOLDER', value: 'AutoBackup', group: 'onedrive', desc: 'Thư mục đích trên OneDrive (tự tạo nếu chưa có)' },

  { kind: 'section', label: '# --- Discord Notification ---' },
  { kind: 'flag', key: 'DISCORD_ENABLED', value: false, group: 'discord', desc: 'Tick để gửi thông báo tổng kết backup qua Discord Webhook' },
  { kind: 'input', key: 'DISCORD_WEBHOOK_URL', value: '', group: 'discord', desc: 'Discord Webhook URL của kênh nhận thông báo (bắt buộc khi bật Discord)' },

  { kind: 'section', label: '# --- Telegram Notification ---' },
  { kind: 'flag', key: 'TELEGRAM_ENABLED', value: false, group: 'telegram', desc: 'Tick để gửi thông báo tổng kết backup vào Group Telegram qua Bot' },
  { kind: 'input', key: 'TELEGRAM_BOT_TOKEN', value: '', group: 'telegram', desc: 'Bot Token tạo từ @BotFather (bắt buộc khi bật Telegram)' },
  { kind: 'input', key: 'TELEGRAM_CHAT_ID', value: '', group: 'telegram', desc: 'ID của Group Telegram đã thêm bot vào, vd: -1001234567890 (bắt buộc khi bật Telegram)' },
];

// Definitions for extra indexed DB instances (POSTGRES_2_*, MYSQL_2_*, MONGO_2_*...).
// Uses "field" (not "key") so template_test.go only checks top-level SERVER_TEMPLATE keys.
const EXTRA_DB_SPECS = {
  postgres: {
    prefix: 'POSTGRES',
    title: 'PostgreSQL',
    baseKeys: ['POSTGRES_', 'PG_DUMP_BIN'],
    fields: [
      { kind: 'flag', field: 'ENABLED', value: true, desc: 'Tick để backup cụm PostgreSQL này' },
      { kind: 'default', field: 'NAME', value: '', desc: 'Tên project: đứng đầu tên file backup và là thư mục con trên SharePoint/OneDrive (vd: project-b). Để trống = dùng tên DB' },
      { kind: 'default', field: 'HOST', value: '127.0.0.1', desc: 'Host PostgreSQL (vd: 127.0.0.1)' },
      { kind: 'default', field: 'PORT', value: '5432', desc: 'Port đã map ra host của container PostgreSQL (vd: 5433)' },
      { kind: 'input', field: 'USER', value: '', desc: 'User có quyền pg_dump (bắt buộc khi bật)' },
      { kind: 'input', field: 'PASS', value: '', desc: 'Mật khẩu PostgreSQL (bắt buộc khi bật)' },
      { kind: 'input', field: 'DATABASE', value: '', desc: 'Tên DB: 1 DB, nhiều DB cách nhau dấu phẩy (db1,db2), hoặc * (cần psql)' },
      { kind: 'default', field: 'DUMP_BIN', value: '', desc: 'Tùy chọn: Để trống = dùng chung PG_DUMP_BIN; điền nếu container cần bản pg_dump riêng' },
    ],
  },
  mysql: {
    prefix: 'MYSQL',
    title: 'MySQL / MariaDB',
    baseKeys: ['MYSQL_'],
    fields: [
      { kind: 'flag', field: 'ENABLED', value: true, desc: 'Tick để backup cụm MySQL/MariaDB này' },
      { kind: 'default', field: 'NAME', value: '', desc: 'Tên project: đứng đầu tên file backup và là thư mục con trên SharePoint/OneDrive (vd: shop-b). Để trống = dùng tên DB' },
      { kind: 'default', field: 'HOST', value: '127.0.0.1', desc: 'Host MySQL/MariaDB (vd: 127.0.0.1)' },
      { kind: 'default', field: 'PORT', value: '3306', desc: 'Port đã map ra host của container MySQL/MariaDB (vd: 3307)' },
      { kind: 'input', field: 'USER', value: '', desc: 'User có quyền mysqldump (bắt buộc khi bật)' },
      { kind: 'input', field: 'PASS', value: '', desc: 'Mật khẩu MySQL/MariaDB (bắt buộc khi bật)' },
      { kind: 'input', field: 'DATABASE', value: '', desc: 'Tên DB: 1 DB, nhiều DB cách nhau dấu phẩy (db1,db2), hoặc * (cần mysql/mariadb)' },
      { kind: 'default', field: 'DUMP_BIN', value: '', desc: 'Tùy chọn: Để trống = dùng chung MYSQL_DUMP_BIN; điền nếu cần binary riêng' },
    ],
  },
  mongo: {
    prefix: 'MONGO',
    title: 'MongoDB',
    baseKeys: ['MONGO_'],
    fields: [
      { kind: 'flag', field: 'ENABLED', value: true, desc: 'Tick để backup cụm MongoDB này' },
      { kind: 'default', field: 'NAME', value: '', desc: 'Tên project: đứng đầu tên file backup và là thư mục con trên SharePoint/OneDrive (vd: logs-b). Để trống = dùng tên DB' },
      { kind: 'default', field: 'URI', value: '', desc: 'Dùng URI HOẶC điền các ô HOST/PORT/USER/PASS bên dưới' },
      { kind: 'default', field: 'HOST', value: '127.0.0.1', desc: 'Host MongoDB (bỏ qua nếu dùng URI)' },
      { kind: 'default', field: 'PORT', value: '27017', desc: 'Port đã map ra host của container MongoDB (vd: 27018)' },
      { kind: 'default', field: 'USER', value: '', desc: 'User MongoDB (để trống nếu không bật auth hoặc dùng URI)' },
      { kind: 'default', field: 'PASS', value: '', desc: 'Mật khẩu MongoDB (để trống nếu không bật auth hoặc dùng URI)' },
      { kind: 'default', field: 'AUTH_DB', value: 'admin', desc: 'Authentication DB của MongoDB (mặc định: admin)' },
      { kind: 'default', field: 'DATABASE', value: '', desc: 'Để trống = gộp toàn bộ instance; điền db1,db2 hoặc * (cần mongosh) = tách từng DB' },
      { kind: 'default', field: 'DUMP_BIN', value: '', desc: 'Tùy chọn: Để trống = dùng chung MONGO_DUMP_BIN; điền nếu cần binary riêng' },
    ],
  },
};

function parseExtraDbKey_(rawKey) {
  const match = /^(POSTGRES|MYSQL|MONGO)_([2-9]|[1-9][0-9]+)_([A-Z0-9_]+)$/.exec(String(rawKey || '').trim());
  if (!match) {
    return null;
  }
  const engine = match[1].toLowerCase();
  const index = Number(match[2]);
  const field = match[3];
  const spec = EXTRA_DB_SPECS[engine];
  if (!spec) {
    return null;
  }
  for (let i = 0; i < spec.fields.length; i++) {
    if (spec.fields[i].field === field) {
      return {
        engine: engine,
        index: index,
        field: field,
        group: engine + '_' + index,
        kind: spec.fields[i].kind,
        value: spec.fields[i].value,
        desc: spec.fields[i].desc,
      };
    }
  }
  return null;
}

function nextExtraDbIndex_(values, engine) {
  const spec = EXTRA_DB_SPECS[engine];
  if (!spec) {
    return 2;
  }
  let maxIndex = 1;
  if (Array.isArray(values)) {
    for (let i = 0; i < values.length; i++) {
      const parsed = parseExtraDbKey_(values[i][0]);
      if (parsed && parsed.engine === engine && parsed.index > maxIndex) {
        maxIndex = parsed.index;
      }
    }
  }
  return maxIndex + 1;
}

function findInsertRowForEngine_(values, engine) {
  const spec = EXTRA_DB_SPECS[engine];
  if (!spec || !Array.isArray(values) || values.length === 0) {
    return 0;
  }
  let lastRow = 0;
  for (let i = 1; i < values.length; i++) {
    const rawKey = String(values[i][0] === undefined || values[i][0] === null ? '' : values[i][0]).trim();
    if (!rawKey) {
      continue;
    }
    for (let j = 0; j < spec.baseKeys.length; j++) {
      const prefix = spec.baseKeys[j];
      if (rawKey === prefix || rawKey.indexOf(prefix) === 0) {
        lastRow = i + 1;
        break;
      }
    }
  }
  return lastRow;
}

function buildExtraDbInstanceRows_(engine, index, label) {
  const spec = EXTRA_DB_SPECS[engine];
  if (!spec) {
    return [];
  }
  const cleanLabel = String(label || '').trim();
  const sectionTitle = cleanLabel
    ? '# --- ' + spec.title + ' #' + index + ' (' + cleanLabel + ') ---'
    : '# --- ' + spec.title + ' #' + index + ' ---';
  const rows = [[sectionTitle, '', '']];
  for (let i = 0; i < spec.fields.length; i++) {
    const item = spec.fields[i];
    const fullKey = spec.prefix + '_' + index + '_' + item.field;
    const val = item.field === 'NAME' ? cleanLabel : item.value;
    rows.push([fullKey, val, item.desc || '']);
  }
  return rows;
}

function resolveTemplateItem_(rawKey, templateByKey) {
  if (templateByKey[rawKey]) {
    return templateByKey[rawKey];
  }
  return parseExtraDbKey_(rawKey);
}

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

function parseEnvRows_(values) {
  const env = {};
  if (!Array.isArray(values)) {
    return env;
  }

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

function readProjectEnv_(sheet) {
  return parseEnvRows_(sheet.getDataRange().getValues());
}

function templateRowValues_(item, serverName) {
  if (item.kind === 'section') {
    return [item.label, '', ''];
  }
  const value = item.key === 'SERVER_NAME' ? (serverName || '') : item.value;
  return [item.key, value, item.desc || ''];
}

function buildTemplateRows_(serverName) {
  const rows = [SERVER_HEADERS.slice()];
  for (let i = 0; i < SERVER_TEMPLATE.length; i++) {
    rows.push(templateRowValues_(SERVER_TEMPLATE[i], serverName));
  }
  return rows;
}

function normalizeKeySet_(existingKeys) {
  const set = {};
  if (!existingKeys) {
    return set;
  }
  if (typeof existingKeys.has === 'function' && typeof existingKeys.forEach === 'function') {
    existingKeys.forEach(function (k) {
      const key = String(k || '').trim();
      if (key) {
        set[key] = true;
      }
    });
    return set;
  }
  if (Array.isArray(existingKeys)) {
    for (let i = 0; i < existingKeys.length; i++) {
      const key = String(existingKeys[i] || '').trim();
      if (key) {
        set[key] = true;
      }
    }
    return set;
  }
  Object.keys(existingKeys).forEach(function (k) {
    if (existingKeys[k]) {
      const key = String(k).trim();
      if (key) {
        set[key] = true;
      }
    }
  });
  return set;
}

function missingTemplateRows_(existingKeys, serverName) {
  const existing = normalizeKeySet_(existingKeys);
  const missing = [];
  let pendingSection = null;

  for (let i = 0; i < SERVER_TEMPLATE.length; i++) {
    const item = SERVER_TEMPLATE[i];
    if (item.kind === 'section') {
      pendingSection = item;
      continue;
    }
    if (existing[item.key]) {
      continue;
    }
    if (pendingSection && !existing[pendingSection.label]) {
      missing.push(templateRowValues_(pendingSection, serverName));
      existing[pendingSection.label] = true;
    }
    missing.push(templateRowValues_(item, serverName));
    existing[item.key] = true;
  }

  return missing;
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
  const ui = SpreadsheetApp.getUi();
  const addDbMenu = ui
    .createMenu('Thêm cụm Database (Docker / Multi-DB)')
    .addItem('PostgreSQL (POSTGRES_N_*)', 'addPostgresInstance')
    .addItem('MySQL / MariaDB (MYSQL_N_*)', 'addMySQLInstance')
    .addItem('MongoDB (MONGO_N_*)', 'addMongoInstance');

  ui.createMenu('Auto-Backup')
    .addItem('Tạo tab server mới', 'createServerTab')
    .addSubMenu(addDbMenu)
    .addItem('Bổ sung biến còn thiếu vào tab hiện tại', 'syncServerTemplateToActiveSheet')
    .addSeparator()
    .addItem('Init _access tab', 'initAccessSheet')
    .addToUi();
}

function addPostgresInstance() {
  promptAndInsertExtraDbInstance_('postgres');
}

function addMySQLInstance() {
  promptAndInsertExtraDbInstance_('mysql');
}

function addMongoInstance() {
  promptAndInsertExtraDbInstance_('mongo');
}

function promptAndInsertExtraDbInstance_(engine) {
  const ui = SpreadsheetApp.getUi();
  const sheet = SpreadsheetApp.getActiveSpreadsheet().getActiveSheet();
  const sheetName = sheet.getName();
  if (sheetName.indexOf(SYSTEM_TAB_PREFIX) === 0) {
    ui.alert('Không thể thêm cụm database vào tab hệ thống "' + sheetName + '".');
    return;
  }

  const spec = EXTRA_DB_SPECS[engine];
  const response = ui.prompt(
    'Thêm cụm ' + spec.title,
    'Nhập tên project cho cụm ' + spec.title + ' (đứng đầu tên file backup và là thư mục con trên cloud, vd: crm; để trống = dùng tên DB):',
    ui.ButtonSet.OK_CANCEL
  );
  if (response.getSelectedButton() !== ui.Button.OK) {
    return;
  }

  const result = insertExtraDbInstance_(sheet, engine, response.getResponseText());
  ui.alert('Đã thêm cụm ' + spec.prefix + '_' + result.index + '_* (' + result.rowsAdded + ' dòng) vào tab "' + sheetName + '".');
}

function insertExtraDbInstance_(sheet, engine, label) {
  const values = sheet.getDataRange().getValues();
  const index = nextExtraDbIndex_(values, engine);
  const newRows = buildExtraDbInstanceRows_(engine, index, label);
  const insertAfter = findInsertRowForEngine_(values, engine);
  const lastRow = sheet.getLastRow();

  if (insertAfter > 0 && insertAfter < lastRow) {
    sheet.insertRowsAfter(insertAfter, newRows.length);
    sheet.getRange(insertAfter + 1, 1, newRows.length, SERVER_HEADERS.length).setValues(newRows);
  } else {
    const startRow = lastRow + 1;
    sheet.getRange(startRow, 1, newRows.length, SERVER_HEADERS.length).setValues(newRows);
  }

  applyServerTemplate_(sheet, sheet.getName());
  return { index: index, rowsAdded: newRows.length };
}

function createServerTab() {
  const ui = SpreadsheetApp.getUi();
  const response = ui.prompt(
    'Tạo tab server mới',
    'Nhập tên tab server (vd: vps-app-prod):',
    ui.ButtonSet.OK_CANCEL
  );
  if (response.getSelectedButton() !== ui.Button.OK) {
    return;
  }

  const serverName = response.getResponseText().trim();
  if (!serverName) {
    ui.alert('Tên server không được để trống.');
    return;
  }
  if (serverName.indexOf(SYSTEM_TAB_PREFIX) === 0) {
    ui.alert('Tên tab không được bắt đầu bằng "' + SYSTEM_TAB_PREFIX + '".');
    return;
  }

  const spreadsheet = SpreadsheetApp.getActiveSpreadsheet();
  if (spreadsheet.getSheetByName(serverName)) {
    ui.alert('Tab "' + serverName + '" đã tồn tại.');
    return;
  }

  const sheet = spreadsheet.insertSheet(serverName);
  applyServerTemplate_(sheet, serverName);
  sheet.setColumnWidth(1, 240);
  sheet.setColumnWidth(2, 280);
  sheet.setColumnWidth(3, 480);
  spreadsheet.setActiveSheet(sheet);
}

function syncServerTemplateToActiveSheet() {
  const ui = SpreadsheetApp.getUi();
  const sheet = SpreadsheetApp.getActiveSpreadsheet().getActiveSheet();
  const name = sheet.getName();
  if (name.indexOf(SYSTEM_TAB_PREFIX) === 0) {
    ui.alert('Không thể áp dụng mẫu cho tab hệ thống "' + name + '".');
    return;
  }

  const added = applyServerTemplate_(sheet, name);
  if (added === 0) {
    ui.alert('Tab "' + name + '" đã có đủ toàn bộ biến mẫu (không ghi đè giá trị hiện có).');
  } else {
    ui.alert('Đã bổ sung ' + added + ' dòng còn thiếu vào tab "' + name + '".');
  }
}

function applyServerTemplate_(sheet, serverName) {
  const initialLastRow = sheet.getLastRow();
  if (initialLastRow === 0) {
    sheet.getRange(1, 1, 1, SERVER_HEADERS.length).setValues([SERVER_HEADERS]);
  } else {
    const firstCell = String(sheet.getRange(1, 1).getValue() || '').trim();
    if (firstCell.toUpperCase() !== 'KEY') {
      if (firstCell !== '') {
        sheet.insertRowBefore(1);
      }
      sheet.getRange(1, 1, 1, SERVER_HEADERS.length).setValues([SERVER_HEADERS]);
    }
  }
  sheet.setFrozenRows(1);

  const existingValues = sheet.getDataRange().getValues();
  const existingKeys = {};
  for (let i = 1; i < existingValues.length; i++) {
    const rawKey = String(existingValues[i][0] === undefined || existingValues[i][0] === null ? '' : existingValues[i][0]).trim();
    if (rawKey) {
      existingKeys[rawKey] = true;
    }
  }

  const missingRows = missingTemplateRows_(existingKeys, serverName);
  if (missingRows.length > 0) {
    const startRow = sheet.getLastRow() + 1;
    sheet.getRange(startRow, 1, missingRows.length, SERVER_HEADERS.length).setValues(missingRows);
  }

  const allValues = sheet.getDataRange().getValues();
  const templateByKey = {};
  for (let i = 0; i < SERVER_TEMPLATE.length; i++) {
    const item = SERVER_TEMPLATE[i];
    if (item.kind !== 'section') {
      templateByKey[item.key] = item;
    }
  }

  // Header row styling
  sheet.getRange(1, 1, 1, SERVER_HEADERS.length)
    .setFontWeight('bold')
    .setBackground('#e8eaed');

  const rowByKey = {};
  const flagRowByGroup = {};
  const inputEntries = [];
  for (let i = 1; i < allValues.length; i++) {
    const rowNum = i + 1;
    const rawKey = String(allValues[i][0] === undefined || allValues[i][0] === null ? '' : allValues[i][0]).trim();
    if (!rawKey) {
      continue;
    }

    if (rawKey.startsWith('#')) {
      sheet.getRange(rowNum, 1, 1, SERVER_HEADERS.length)
        .setFontWeight('bold')
        .setBackground('#f1f3f4');
      continue;
    }

    rowByKey[rawKey] = rowNum;
    const item = resolveTemplateItem_(rawKey, templateByKey);
    if (!item) {
      continue;
    }

    const valueCell = sheet.getRange(rowNum, 2);
    if (item.kind === 'flag') {
      if (item.group) {
        flagRowByGroup[item.group] = rowNum;
      }
      const cur = allValues[i][1];
      if (typeof cur === 'string') {
        const lower = cur.trim().toLowerCase();
        if (lower === 'true' || lower === 'false') {
          valueCell.setValue(lower === 'true');
        }
      } else if (cur === '' || cur === null || cur === undefined) {
        valueCell.setValue(Boolean(item.value));
      }
      valueCell.insertCheckboxes();
    } else {
      valueCell.setNumberFormat('@');
      if (item.kind === 'input') {
        valueCell.setBackground('#fff8d6');
        inputEntries.push({ rowNum: rowNum, group: item.group });
      } else if (item.kind === 'note') {
        valueCell.setBackground('#eef5ff');
      }
    }

    const descCell = allValues[i][2];
    const hasDesc = descCell !== undefined && descCell !== null && String(descCell).trim() !== '';
    if (!hasDesc && item.desc) {
      sheet.getRange(rowNum, 3).setValue(item.desc);
    }
  }

  // Highlight required input cells red when their controlling flag is enabled and the value is empty.
  const rules = [];
  for (let i = 0; i < inputEntries.length; i++) {
    const entry = inputEntries[i];
    let formula = '';
    if (entry.group === 'azure' && flagRowByGroup.sharepoint && flagRowByGroup.onedrive) {
      formula = '=AND(OR($B$' + flagRowByGroup.sharepoint + '=TRUE,$B$' + flagRowByGroup.onedrive + '=TRUE),$B' + entry.rowNum + '="")';
    } else if (flagRowByGroup[entry.group]) {
      formula = '=AND($B$' + flagRowByGroup[entry.group] + '=TRUE,$B' + entry.rowNum + '="")';
    }
    if (!formula) {
      continue;
    }

    rules.push(
      SpreadsheetApp.newConditionalFormatRule()
        .whenFormulaSatisfied(formula)
        .setBackground('#f4cccc')
        .setRanges([sheet.getRange(entry.rowNum, 2)])
        .build()
    );
  }
  sheet.setConditionalFormatRules(rules);

  return missingRows.length;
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
