import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const code = fs.readFileSync('templates/Code.gs', 'utf8');

function createMockSheet(name, initialRows = []) {
  const data = initialRows.map((r) => [...r]);
  const widths = {};
  let frozenRows = 0;
  let condRules = [];
  const checkboxes = new Set();
  const numberFormats = {};
  const backgrounds = {};
  const fontWeights = {};

  function ensureSize(r, c) {
    while (data.length < r) data.push(['', '', '']);
    for (let i = 0; i < data.length; i++) {
      while (data[i].length < c) data[i].push('');
    }
  }

  function makeRange(row, col, numRows = 1, numCols = 1) {
    return {
      getValues() {
        ensureSize(row + numRows - 1, col + numCols - 1);
        const out = [];
        for (let r = 0; r < numRows; r++) {
          out.push(data[row - 1 + r].slice(col - 1, col - 1 + numCols));
        }
        return out;
      },
      getValue() {
        ensureSize(row, col);
        return data[row - 1][col - 1];
      },
      setValues(values) {
        ensureSize(row + values.length - 1, col + values[0].length - 1);
        for (let r = 0; r < values.length; r++) {
          for (let c = 0; c < values[r].length; c++) {
            data[row - 1 + r][col - 1 + c] = values[r][c];
          }
        }
        return this;
      },
      setValue(v) {
        ensureSize(row, col);
        data[row - 1][col - 1] = v;
        return this;
      },
      insertCheckboxes() {
        checkboxes.add(`${row}:${col}`);
        return this;
      },
      setNumberFormat(fmt) {
        numberFormats[`${row}:${col}`] = fmt;
        return this;
      },
      setBackground(color) {
        for (let r = 0; r < numRows; r++) {
          for (let c = 0; c < numCols; c++) {
            backgrounds[`${row + r}:${col + c}`] = color;
          }
        }
        return this;
      },
      setFontWeight(weight) {
        for (let r = 0; r < numRows; r++) {
          for (let c = 0; c < numCols; c++) {
            fontWeights[`${row + r}:${col + c}`] = weight;
          }
        }
        return this;
      },
      _addr: { row, col, numRows, numCols },
    };
  }

  return {
    getName: () => name,
    getLastRow: () => data.length,
    getMaxRows: () => Math.max(data.length, 100),
    getDataRange: () => {
      if (data.length === 0) return makeRange(1, 1, 1, 3);
      return makeRange(1, 1, data.length, 3);
    },
    getRange: makeRange,
    insertRowBefore(rowIndex) {
      data.splice(rowIndex - 1, 0, ['', '', '']);
    },
    insertRowsAfter(afterRow, howMany) {
      const blanks = Array.from({ length: howMany }, () => ['', '', '']);
      data.splice(afterRow, 0, ...blanks);
    },
    setFrozenRows(n) { frozenRows = n; },
    setColumnWidth(col, w) { widths[col] = w; },
    setConditionalFormatRules(rules) { condRules = rules; },
    _state: () => ({ data, widths, frozenRows, condRules, checkboxes, numberFormats, backgrounds, fontWeights }),
  };
}

const sandbox = {
  ContentService: {
    MimeType: { JSON: 'application/json' },
    createTextOutput: (text) => ({ setMimeType: () => text }),
  },
  Utilities: {
    DigestAlgorithm: { SHA_256: 'SHA_256' },
    Charset: { UTF_8: 'UTF_8' },
    computeDigest: () => [],
  },
  SpreadsheetApp: {
    getUi: () => { throw new Error('UI should not be called directly in pure tests'); },
    getActiveSpreadsheet: () => { throw new Error('Not set'); },
    newConditionalFormatRule: () => {
      const rule = { formula: '', bg: '', ranges: [] };
      const builder = {
        whenFormulaSatisfied(f) { rule.formula = f; return builder; },
        setBackground(bg) { rule.bg = bg; return builder; },
        setRanges(r) { rule.ranges = r.map((x) => x._addr); return builder; },
        build() { return rule; },
      };
      return builder;
    },
  },
};

vm.createContext(sandbox);
vm.runInContext(code, sandbox, { filename: 'templates/Code.gs' });

// 1. buildTemplateRows_('vps-a')
const rows = sandbox.buildTemplateRows_('vps-a');
assert.deepEqual(Array.from(rows[0]), ['KEY', 'VALUE', 'MÔ TẢ']);
const byKey = new Map(rows.filter((r) => r[0] && !String(r[0]).startsWith('#') && r[0] !== 'KEY').map((r) => [r[0], r[1]]));
assert.equal(byKey.get('SERVER_NAME'), 'vps-a');
assert.equal(byKey.get('SERVER_IP'), '');
assert.equal(byKey.get('NGINX_ENABLED'), true);
assert.equal(byKey.get('POSTGRES_ENABLED'), false);
assert.equal(byKey.get('MYSQL_ENABLED'), false);
assert.equal(byKey.get('MONGO_ENABLED'), false);
assert.equal(byKey.get('ONEDRIVE_ENABLED'), true);
assert.equal(byKey.get('SHAREPOINT_ENABLED'), false);
assert.equal(byKey.has('POSTGRES_SSLMODE'), false, 'POSTGRES_SSLMODE must be removed');

// 2. parseEnvRows_ on template matrix
const parsed = sandbox.parseEnvRows_(rows);
assert.equal(parsed.SERVER_NAME, 'vps-a');
assert.equal(parsed.NGINX_ENABLED, 'true');
assert.equal(parsed.POSTGRES_ENABLED, 'false');
assert.equal(parsed.MYSQL_ENABLED, 'false');
assert.equal(parsed.MONGO_ENABLED, 'false');
assert.equal(parsed.ONEDRIVE_ENABLED, 'true');
assert.equal(parsed.SHAREPOINT_ENABLED, 'false');
assert.equal('KEY' in parsed, false, 'header row must be ignored');
for (const k of Object.keys(parsed)) {
  assert.equal(k.startsWith('#'), false, `section row leaked: ${k}`);
}
assert.equal('MÔ TẢ' in parsed, false);

// 3. missingTemplateRows_ idempotency
const allKeysAndSections = rows.slice(1).map((r) => r[0]);
assert.deepEqual(Array.from(sandbox.missingTemplateRows_(allKeysAndSections, 'vps-a')), []);
assert.deepEqual(Array.from(sandbox.missingTemplateRows_(new Set(allKeysAndSections), 'vps-a')), []);
assert.equal(sandbox.missingTemplateRows_(['POSTGRES_HOST', 'MYSQL_HOST'], 'vps-a').length > 0, true);
assert.equal(
  sandbox.missingTemplateRows_(['POSTGRES_HOST'], 'vps-a').some((r) => r[0] === 'POSTGRES_HOST'),
  false,
  'existing key must not be duplicated'
);

// 4. applyServerTemplate_ on fresh tab + repeat (idempotency)
const fresh = createMockSheet('vps-new');
const added1 = sandbox.applyServerTemplate_(fresh, 'vps-new');
assert.equal(added1, rows.length - 1);
const st1 = fresh._state();
assert.equal(st1.frozenRows, 1);
assert.equal(st1.condRules.length > 0, true);
assert.equal(st1.checkboxes.size, 8, 'expected 8 flag checkboxes (pg, mysql, mongo, nginx, sp, od, discord, telegram)');
assert.equal(st1.condRules.some((r) => /=AND\(\$B\$\d+=TRUE,\$B\d+=""\)/.test(r.formula)), true);
assert.equal(st1.condRules.some((r) => /=AND\(OR\(\$B\$\d+=TRUE,\$B\$\d+=TRUE\),\$B\d+=""\)/.test(r.formula)), true);

// Running again adds 0 rows and keeps existing rule count identical
const ruleCount1 = st1.condRules.length;
const added2 = sandbox.applyServerTemplate_(fresh, 'vps-new');
assert.equal(added2, 0);
assert.equal(fresh._state().condRules.length, ruleCount1);

// 5. applyServerTemplate_ on legacy tab WITHOUT header preserves existing values
const legacy = createMockSheet('legacy-vps', [
  ['POSTGRES_ENABLED', 'true', 'custom note'],
  ['POSTGRES_DATABASE', 'mydb', ''],
  ['NGINX_ENABLED', 'false', ''],
]);
const addedLegacy = sandbox.applyServerTemplate_(legacy, 'legacy-vps');
assert.equal(addedLegacy > 0, true);
const legacyParsed = sandbox.parseEnvRows_(legacy._state().data);
assert.equal(legacyParsed.POSTGRES_ENABLED, 'true', 'must preserve existing string true as checkbox true');
assert.equal(legacyParsed.POSTGRES_DATABASE, 'mydb', 'must preserve existing database value');
assert.equal(legacyParsed.NGINX_ENABLED, 'false', 'must NOT overwrite existing NGINX_ENABLED=false');
assert.equal(legacy._state().data[1][2], 'custom note', 'must preserve existing description');
assert.equal(legacy._state().data[0][0], 'KEY', 'must insert header row before existing keys');
assert.equal(sandbox.applyServerTemplate_(legacy, 'legacy-vps'), 0, 'second run on legacy tab must be idempotent');

// 6. Multi-instance DB blocks via insertExtraDbInstance_
const pg2 = sandbox.insertExtraDbInstance_(fresh, 'postgres', 'proj-b');
assert.equal(pg2.index, 2);
const pg3 = sandbox.insertExtraDbInstance_(fresh, 'postgres', 'proj-c');
assert.equal(pg3.index, 3);
const my2 = sandbox.insertExtraDbInstance_(fresh, 'mysql', 'shop-b');
assert.equal(my2.index, 2);
const mg2 = sandbox.insertExtraDbInstance_(fresh, 'mongo', 'logs-b');
assert.equal(mg2.index, 2);

const multiState = fresh._state();
const multiParsed = sandbox.parseEnvRows_(multiState.data);
assert.equal(multiParsed.POSTGRES_2_ENABLED, 'true');
assert.equal(multiParsed.POSTGRES_2_NAME, 'proj-b');
assert.equal(multiParsed.POSTGRES_3_NAME, 'proj-c');
assert.equal(multiParsed.MYSQL_2_ENABLED, 'true');
assert.equal(multiParsed.MYSQL_2_NAME, 'shop-b');
assert.equal(multiParsed.MONGO_2_ENABLED, 'true');
assert.equal(multiParsed.MONGO_2_NAME, 'logs-b');

// Verify POSTGRES_2_* is inserted before MySQL section (grouped with PostgreSQL)
const keysInOrder = multiState.data.map((r) => r[0]);
assert.equal(
  keysInOrder.indexOf('POSTGRES_2_ENABLED') < keysInOrder.indexOf('MYSQL_ENABLED'),
  true,
  'POSTGRES_2_* should be grouped before MYSQL_ENABLED'
);
assert.equal(
  keysInOrder.indexOf('POSTGRES_3_ENABLED') < keysInOrder.indexOf('MYSQL_ENABLED'),
  true,
  'POSTGRES_3_* should be grouped before MYSQL_ENABLED'
);

// Verify conditional formatting rules cover POSTGRES_2_* required inputs and remain idempotent
const pg2FlagRow = keysInOrder.indexOf('POSTGRES_2_ENABLED') + 1;
assert.equal(
  multiState.condRules.some((r) => r.formula.startsWith(`=AND($B$${pg2FlagRow}=TRUE,`)),
  true,
  'expected conditional formatting rule referencing POSTGRES_2_ENABLED row'
);
const ruleCountMulti = multiState.condRules.length;
assert.equal(sandbox.applyServerTemplate_(fresh, 'vps-new'), 0, 'applyServerTemplate_ must remain idempotent with extra DB instances');
assert.equal(fresh._state().condRules.length, ruleCountMulti, 'conditional formatting rules for extra DB instances must be preserved');

console.log('ALL CODE.GS HARNESS CHECKS PASSED');
console.log(`template_rows=${rows.length - 1} parsed_keys=${Object.keys(parsed).length} checkboxes=${st1.checkboxes.size} cond_rules=${ruleCount1}`);
