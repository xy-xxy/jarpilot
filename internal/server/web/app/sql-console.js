// ---- 查询控制台 ----
const DB_FAVORITES_KEY_PREFIX = 'jarpilot_db_favorites_v1:';
function dbFavoritesStorageKey() {
  return DB_FAVORITES_KEY_PREFIX + encodeURIComponent(myUsername || '');
}
const LEGACY_DB_FILTER_OPS = new Set(['eq', 'contains', 'is_null', 'not_null']);
const DB_FILTER_OPS_V1 = [
  ['eq', '等于'],
  ['contains', '包含文本'],
  ['is_null', '是 NULL'],
  ['not_null', '不是 NULL']
];
const DB_FILTER_OPS_V2 = [
  ['eq', '等于'],
  ['ne', '不等于'],
  ['gt', '大于'],
  ['gte', '大于等于'],
  ['lt', '小于'],
  ['lte', '小于等于'],
  ['contains', '包含文本'],
  ['starts_with', '前缀匹配'],
  ['ends_with', '后缀匹配'],
  ['is_null', '是 NULL'],
  ['not_null', '不是 NULL']
];
const MONGO_READ_COMMANDS = new Set(['ping', 'hello', 'isMaster', 'ismaster', 'buildInfo', 'buildinfo', 'listCollections', 'listDatabases', 'listIndexes', 'find', 'count', 'distinct', 'collStats', 'dbStats', 'explain']);

function dbVisualCapable(node, type) {
  if (!node || !node.db_data) return false;
  if (type === 'redis') return true;
  if (type === 'dm') return !!node.db_data_v2;
  if (type === 'sqlite') return node.arch !== '386';
  return ['mysql', 'mariadb', 'postgresql', 'oracle', 'sqlserver'].includes(type);
}

function dbNodeHasDataV2(context = dbContext) {
  return !!(context && nodes.find(item => item.id === context.target.node)?.db_data_v2);
}

function dbFallbackNotice(node, type, upgrade) {
  if (type === 'cache') return 'InterSystems Caché 连接仅支持连通探测与临时端口代理，不支持在线查询或可视化数据管理；请在数据库连接列表开启“端口代理”后使用本地客户端连接。';
  const noConsole = !dbCanRunConsole(type) ? ' 当前账号不能使用命令控制台。' : '';
  if (type === 'mongodb') return 'MongoDB 连接使用命令控制台执行 JSON 命令或 db.集合.find(...) 查询；可视化表格管理暂不支持。' + noConsole;
  if (type === 'sqlite' && node && node.arch === '386') return '32 位 Agent 仅支持 SQLite 文件头探测，不支持在线 SQL 查询与可视化表格管理；请使用 64 位 Agent。';
  if (type === 'dm') return '达梦连接的可视化表格管理需升级目标 Agent；当前可使用 SQL 控制台。' + upgrade + noConsole;
  return `该 Agent 尚不支持可视化数据管理，请升级 Agent。${upgrade}${noConsole}`;
}

function openDBConsole(name, type) {
  const conn = dbFor === selId && dbList.find(item => item.name === name);
  const target = dbTarget(selId, conn || { name, type });
  dbConsoleName = name; dbConsoleType = type;
  const node = nodes.find(item => item.id === selId);
  const capable = dbVisualCapable(node, type);
  const context = dbContext = { target, session: ++dbSession, listed: !!conn, capable, tab: capable ? 'data' : 'console', query: '', rawResult: null, rawResults: [], activeReadQueries: 0, rawTicket: 0, readTicket: 0, sql: null, rowEditor: null, sqlDrafts: new Map(), redis: { cursor: '0', next: '0', loaded: false, scanBusy: false, appended: false, appendCapped: false, rawPattern: null, rawPatternInput: '', history: [], pattern: '*', keys: [], view: 'tree', sep: ':', expanded: new Set(), keyTypes: new Map(), treeFolders: [] }, redisEditor: null };
  document.getElementById('dbTitle').textContent = `${dbTypeName(type)} · ${target.label}`;
  const isSQL = dbIsSQL(type);
  const ph = type === 'redis' ? '例如 GET example:key；一次执行一条命令'
    : type === 'mongodb' ? '例如 {"ping": 1} 或 show collections 或 db.users.find({}).limit(50)'
    : type === 'dm' || type === 'oracle' ? 'SQL，如：SELECT * FROM t FETCH FIRST 50 ROWS ONLY'
    : type === 'sqlserver' ? 'SQL，如：SELECT TOP 100 * FROM t'
    : 'SQL，如：SELECT * FROM t LIMIT 100';
  const upgrade = assignedRoleAction('agent.upgrade', canManage()) && node && node.preserve_upgrade ? '<button onclick="upgradeDBAgent()">升级 Agent</button>' : '';
  const execHint = type === 'redis' ? 'Ctrl/⌘+Enter 执行（有选区时执行选中）；一次一条命令。'
    : type === 'mongodb' ? 'Ctrl/⌘+Enter 执行（有选区时执行选中）；支持 JSON runCommand 或 show dbs / show collections / db.集合.find(...)。'
    : 'Ctrl/⌘+Enter 执行（有选区时执行选中）；只读 SQL 可同时运行最多 64 条；多条 SQL 用分号分隔，同一事务执行，失败全部回滚（最多 200 条）。';
  document.getElementById('dbBody').innerHTML = `<div id="dbContextNotice" class="d-note" role="status"></div><div id="dbIdentityInfo"></div>
    ${context.capable ? `<div class="page-tabs" role="tablist" aria-label="数据库"><button id="dbDataTab" type="button" role="tab" aria-selected="true" onclick="dbSelectTab('data')">可视化数据</button>${dbCanRunConsole(type) ? '<button id="dbConsoleTab" type="button" role="tab" aria-selected="false" onclick="dbSelectTab(\'console\')">SQL / 命令控制台</button>' : ''}</div><div id="dbDataPane"></div>` : `<div class="d-note">${dbFallbackNotice(node, type, upgrade)}</div>`}
    ${dbCanRunConsole(type) ? `<div id="dbConsolePane" ${context.tab === 'data' ? 'hidden' : ''}>
      <div class="responsive-toolbar" style="margin-bottom:6px"><label>快捷模板 <select id="dbQueryTemplate" onchange="dbApplyQueryTemplate(this.value)">${dbQueryTemplates(type).map((template, index) => `<option value="${index}">${esc(template.name)}</option>`).join('')}</select></label><button id="dbSaveFavoriteBtn" type="button" data-role-action="database.query" onclick="addDBFavorite()">☆ 收藏当前语句</button></div>
      <textarea id="dbQ" rows="4" placeholder="${esc(ph)}" oninput="dbContext.query=this.value;dbSyncSelectionState()" onselect="dbSyncSelectionState()" onkeyup="dbSyncSelectionState()" onmouseup="dbSyncSelectionState()" onkeydown="dbHandleQueryKeydown(event)" style="display:block;width:100%;min-width:0;padding:8px;font-family:ui-monospace,monospace"></textarea>
      <details id="dbSavedQueries" hidden><summary id="dbSavedQueriesSummary">收藏的常用语句</summary><div class="d-note">按数据库类型分组保存在此浏览器，点击即可填入输入框。</div><div id="dbSavedQueriesList" class="command-history-list"></div></details>
      <details id="dbQueryHistory"><summary>${isSQL ? '最近执行的 SQL' : '最近执行的命令'}</summary><div class="responsive-toolbar" style="justify-content:space-between;margin:4px 0"><span class="d-note" style="margin:0">仅保存在此浏览器，不保存查询结果。</span><span id="dbClearHistorySlot"></span></div><div id="dbQueryHistoryList" class="command-history-list"></div></details>
      <div class="responsive-toolbar" style="margin-top:8px"><button id="dbQueryRun" class="primary" onclick="runDBQuery(false)">执行</button><button id="dbQueryRunSel" type="button" onclick="runDBQuery(true)" disabled>执行选中</button><button id="dbClearResultBtn" type="button" data-role-action="database.query" onclick="clearDBResults()">清空结果</button>${isSQL ? '<span id="dbReadActive" class="d-note">并行查询 0/64</span>' : ''}<span class="d-note" style="margin:0">${execHint}写入或未知命令将确认目标。</span></div><div id="dbResult" style="margin-top:10px"></div></div>` : ''}`;
  renderSQLHistory(context);
  renderDBFavorites(context);
  dbSyncSelectionState();
  openDrawer('dbDrawer');
  dbRenderIdentity(context);
  if (context.capable) dbInitData(context);
  setTimeout(() => { const input = document.getElementById('dbQ'); if (dbContextCurrent(context) && context.tab === 'console' && input) input.focus(); }, 100);
}

function dbConnSwitchConns(context) {
  const target = context.target;
  const list = dbFor === target.node ? dbList : [];
  return list.some(c => c.name === target.name) ? list : [{ name: target.name, type: target.type }, ...list];
}

function dbConnSwitchOptionsHtml(conns, currentName) {
  return conns.map(c => {
    const isCache = c.type === 'cache';
    return `<option value="${esc(c.name)}" ${c.name === currentName ? 'selected' : ''} ${isCache ? 'disabled' : ''}>${esc(c.name)} · ${esc(dbTypeName(c.type))}${isCache ? '（仅端口代理）' : ''}</option>`;
  }).join('');
}

function dbRenderConnSwitch(context = dbContext) {
  const wrap = document.getElementById('dbConnSwitchWrap');
  if (!wrap || !context) return;
  const conns = dbConnSwitchConns(context);
  const show = conns.length > 1;
  wrap.hidden = !show;
  if (!show) { wrap.innerHTML = ''; return; }
  let sel = document.getElementById('dbConnSwitch');
  if (!sel) {
    wrap.innerHTML = '<label for="dbConnSwitch" class="d-note" style="margin:0;white-space:nowrap">切换连接</label><select id="dbConnSwitch" aria-label="切换数据库连接" onchange="dbSwitchConnection(this.value)" style="max-width:min(260px,100%);min-width:0;margin:0"></select>';
    sel = document.getElementById('dbConnSwitch');
  }
  sel.innerHTML = dbConnSwitchOptionsHtml(conns, context.target.name);
}

function dbSwitchConnection(name) {
  if (!name || dbFor !== selId) return;
  const conn = dbList.find(item => item.name === name);
  if (!conn || conn.type === 'cache') {
    if (dbContext) { const sel = document.getElementById('dbConnSwitch'); if (sel) sel.value = dbContext.target.name; }
    return;
  }
  if (dbContext && dbContextCurrent(dbContext) && conn.name === dbContext.target.name) return;
  ++dbOpenTicket;
  openDBConsole(conn.name, conn.type);
}

function dbRenderIdentity(context = dbContext) {
  const box = document.getElementById('dbIdentityInfo');
  if (!box || !context) return;
  const target = context.target, sql = dbIsSQL(target.type);
  const currentTable = sql ? context.sql && context.sql.table || '' : '';
  const currentKey = target.type === 'redis' ? context.redisEditor && context.redisEditor.key : '';
  const dbLabel = target.type === 'redis' ? 'Redis 库号' : target.type === 'sqlite' ? '数据库文件' : target.type === 'cache' ? 'Namespace' : '数据库 / Schema';
  const item = (label, value, kind) => `<div style="min-width:0;display:flex;align-items:center;gap:6px"><span class="d-note" style="margin:0;white-space:nowrap">${label}</span><code style="min-width:0;overflow-wrap:anywhere;user-select:text">${value ? esc(value) : '<span class="d-note">（未选择）</span>'}</code><button type="button" data-db-copy="${kind}" title="复制${label}" ${value ? '' : 'disabled'}>复制</button></div>`;
  box.innerHTML = `<div class="card" style="padding:8px 10px;margin:0 0 10px;background:var(--bg)"><div style="display:flex;flex-wrap:wrap;align-items:center;gap:6px 14px">
    <div id="dbConnSwitchWrap" hidden style="min-width:0;max-width:100%;display:flex;align-items:center;gap:6px"></div>
    ${item('连接名', target.name, 'connection')}${item(dbLabel, target.dbName, 'database')}
    ${sql ? item('当前表', currentTable, 'table') : target.type === 'redis' ? item('当前键', currentKey, 'key') : ''}
  </div></div>`;
  dbRenderConnSwitch(context);
  box.querySelectorAll('[data-db-copy]').forEach(button => button.addEventListener('click', () => dbCopyIdentity(button.dataset.dbCopy)));
}

async function dbCopyIdentity(kind) {
  const context = dbContext;
  if (!dbRequireContext(context)) return;
  const value = kind === 'connection' ? context.target.name
    : kind === 'database' ? context.target.dbName
    : kind === 'table' ? context.sql && context.sql.table || ''
    : context.redisEditor && context.redisEditor.key;
  if (value == null || value === '') { toast('当前没有可复制的名称。', true); return; }
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) await navigator.clipboard.writeText(value);
    else {
      const input = document.createElement('textarea'); input.value = value; input.style.cssText = 'position:fixed;left:-10000px;top:0';
      document.body.appendChild(input); input.select(); const copied = document.execCommand('copy'); input.remove();
      if (!copied) throw new Error('浏览器未允许复制');
    }
    toast('已复制：' + (kind === 'connection' ? '连接名' : kind === 'database' ? '库名' : kind === 'table' ? '表名' : '键名'));
  } catch (error) { toast('复制失败：' + error.message, true); }
}

function dbContextCurrent(context) {
  if (!context || context !== dbContext || context.session !== dbSession || context.target.node !== selId || !document.getElementById('dbDrawer').classList.contains('open')) return false;
  return context.listed ? dbTargetMatches(context.target) : !(dbFor === context.target.node && dbList.some(conn => conn.name === context.target.name));
}
function dbUpdateContextStatus() {
  if (!dbContext || !document.getElementById('dbDrawer').classList.contains('open')) return;
  const valid = dbContextCurrent(dbContext), notice = document.getElementById('dbContextNotice');
  if (notice) notice.textContent = valid ? '' : '连接配置或目标机器已变化，请重新打开连接。当前输入已保留，旧凭据不能继续写入。';
  if (valid) {
    dbRenderConnSwitch(dbContext);
  } else {
    const canSwitch = dbContext.target.node === selId && dbFor === selId && dbList.some(c => c.type !== 'cache');
    if (canSwitch) dbRenderConnSwitch(dbContext);
    document.querySelectorAll('#dbBody button,#dbBody select').forEach(control => {
      if (control.id === 'dbConnSwitch' && canSwitch) return;
      control.disabled = true;
    });
  }
}
function dbRequireContext(context, write = false) {
  if (!dbContextCurrent(context)) { dbUpdateContextStatus(); toast('数据库连接已变化，请重新打开后重试。', true); return false; }
  if (write && (!dbCanWriteData() || !dbTargetMatches(context.target))) { toast('当前账号无权修改数据库数据，或目标连接已变化。', true); return false; }
  return true;
}
function upgradeDBAgent() { if (dbRequireContext(dbContext)) pickAgentUp(); }
function dbSelectTab(tab) {
  if (!dbRequireContext(dbContext) || tab === 'console' && !dbCanRunConsole(dbContext.target.type)) return;
  dbContext.tab = tab;
  const data = document.getElementById('dbDataPane'), consolePane = document.getElementById('dbConsolePane');
  if (data) data.hidden = tab !== 'data'; if (consolePane) consolePane.hidden = tab !== 'console';
  document.getElementById('dbDataTab')?.setAttribute('aria-selected', String(tab === 'data'));
  document.getElementById('dbConsoleTab')?.setAttribute('aria-selected', String(tab === 'console'));
}
function dbQueryTemplates(type) {
  if (type === 'redis') return [{ name: '选择模板…', query: '' }, { name: '连接测试', query: 'PING' }, { name: '读取字符串', query: 'GET example:key' }, { name: '查看类型', query: 'TYPE example:key' }, { name: '查看剩余时间', query: 'TTL example:key' }];
  if (type === 'mongodb') return [
    { name: '选择模板…', query: '' },
    { name: '连接测试 ({"ping": 1})', query: '{"ping": 1}' },
    { name: '列出数据库 (show dbs)', query: 'show dbs' },
    { name: '列出集合 (show collections)', query: 'show collections' },
    { name: '查询集合文档', query: 'db.your_collection.find({}, {}).limit(50)' },
    { name: '统计文档数', query: 'db.your_collection.countDocuments({})' },
    { name: 'runCommand 查询 JSON', query: '{\n  "find": "your_collection",\n  "filter": {},\n  "limit": 50\n}' },
    { name: '聚合查询 JSON', query: '{\n  "aggregate": "your_collection",\n  "pipeline": [\n    { "$limit": 50 }\n  ],\n  "cursor": {}\n}' }
  ];
  return [
    { name: '选择模板…', query: '' },
    { name: '列出表', query: type === 'oracle' || type === 'dm' ? 'SELECT TABLE_NAME FROM USER_TABLES ORDER BY TABLE_NAME' : type === 'postgresql' || type === 'sqlserver' ? "SELECT TABLE_SCHEMA, TABLE_NAME\nFROM INFORMATION_SCHEMA.TABLES\nWHERE TABLE_SCHEMA NOT IN ('pg_catalog', 'information_schema')\nORDER BY 1, 2" : type === 'sqlite' ? "SELECT name, type FROM sqlite_master WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite_%' ORDER BY name" : 'SHOW TABLES' },
    { name: '查询示例', query: type === 'oracle' ? 'SELECT * FROM your_table WHERE ROWNUM <= 50' : type === 'sqlserver' ? 'SELECT TOP 50 *\nFROM your_table' : type === 'dm' ? 'SELECT * FROM your_table FETCH FIRST 50 ROWS ONLY' : 'SELECT *\nFROM your_table\nLIMIT 50' },
    { name: '统计行数', query: 'SELECT COUNT(*) FROM your_table' }
  ];
}
function dbApplyQueryTemplate(index) {
  if (!dbRequireContext(dbContext) || !dbCanRunConsole(dbContext.target.type)) return;
  const template = dbQueryTemplates(dbContext.target.type)[Number(index)]; if (!template || !template.query) return;
  document.getElementById('dbQ').value = template.query; dbContext.query = template.query;
  dbSyncSelectionState();
}

function dbSelectedQueryText() {
  const input = document.getElementById('dbQ');
  if (!input || input.selectionStart === input.selectionEnd) return '';
  return input.value.slice(input.selectionStart, input.selectionEnd).trim();
}

function dbSyncSelectionState() {
  const btn = document.getElementById('dbQueryRunSel');
  if (!btn) return;
  const busy = !!(dbContext && dbWriteBusy.has(dbContext.target.key));
  btn.disabled = busy || !dbSelectedQueryText();
}
document.addEventListener('selectionchange', () => { if (document.getElementById('dbQ')) dbSyncSelectionState(); });

function dbHandleQueryKeydown(event) {
  if (event.key === 'Enter' && (event.ctrlKey || event.metaKey) && !event.isComposing) {
    event.preventDefault();
    runDBQuery(!!dbSelectedQueryText());
    return;
  }
  if (event.key === 'Tab' && !event.ctrlKey && !event.metaKey && !event.altKey && !event.isComposing) {
    event.preventDefault();
    const input = event.currentTarget, val = input.value, start = input.selectionStart, end = input.selectionEnd;
    const isMultiLine = start !== end && val.slice(start, end).includes('\n');
    if (!isMultiLine) {
      if (!event.shiftKey) {
        input.value = val.slice(0, start) + '  ' + val.slice(end);
        input.setSelectionRange(start + 2, start + 2);
      } else {
        const lineStart = val.lastIndexOf('\n', start - 1) + 1;
        const removed = val.startsWith('  ', lineStart) ? 2 : (val[lineStart] === ' ' || val[lineStart] === '\t') ? 1 : 0;
        if (removed > 0) {
          input.value = val.slice(0, lineStart) + val.slice(lineStart + removed);
          input.setSelectionRange(Math.max(lineStart, start - removed), Math.max(lineStart, end - removed));
        }
      }
    } else {
      const lineStart = val.lastIndexOf('\n', start - 1) + 1;
      const effectiveEnd = end > lineStart && val[end - 1] === '\n' ? end - 1 : end;
      const lineEndIdx = val.indexOf('\n', effectiveEnd);
      const blockEnd = lineEndIdx < 0 ? val.length : lineEndIdx;
      const lines = val.slice(lineStart, blockEnd).split('\n');
      if (!event.shiftKey) {
        const replaced = lines.map(line => '  ' + line).join('\n');
        input.value = val.slice(0, lineStart) + replaced + val.slice(blockEnd);
        const nextStart = start === lineStart ? lineStart : start + 2;
        input.setSelectionRange(nextStart, end + lines.length * 2);
      } else {
        let firstRemoved = 0, totalRemoved = 0;
        const replaced = lines.map((line, idx) => {
          const r = line.startsWith('  ') ? 2 : (line[0] === ' ' || line[0] === '\t') ? 1 : 0;
          if (idx === 0) firstRemoved = r;
          totalRemoved += r;
          return line.slice(r);
        }).join('\n');
        if (totalRemoved > 0) {
          input.value = val.slice(0, lineStart) + replaced + val.slice(blockEnd);
          const nextStart = start === lineStart ? lineStart : Math.max(lineStart, start - firstRemoved);
          input.setSelectionRange(nextStart, Math.max(nextStart, end - totalRemoved));
        }
      }
    }
    if (dbContext) dbContext.query = input.value;
    dbSyncSelectionState();
  }
}

function dbHistoryKind(type) {
  return type === 'redis' ? 'redis-cmd' : type === 'mongodb' ? 'mongo-cmd' : 'sql';
}
function sqlHistoryScope(context) { return JSON.stringify([context.target.node, context.target.name]); }
function renderSQLHistory(context = dbContext) {
  const box = document.getElementById('dbQueryHistoryList'), clearSlot = document.getElementById('dbClearHistorySlot');
  if (!box || !context) return;
  const entries = readCommandHistory(dbHistoryKind(context.target.type), sqlHistoryScope(context));
  if (clearSlot) clearSlot.innerHTML = entries.length ? '<button id="dbClearHistoryBtn" type="button" data-role-action="database.query" onclick="clearDBHistory()">清空历史</button>' : '';
  box.innerHTML = entries.length ? entries.map((query, index) => `<div class="command-history-item"><button type="button" class="command-history-pick" data-role-action="database.query" onclick="restoreSQLHistory(${index})">${esc(query.replace(/\s+/g, ' ').slice(0, 180))}</button><button type="button" class="command-history-del" data-role-action="database.query" title="删除此条历史" aria-label="删除此条历史" onclick="removeDBHistory(${index})">×</button></div>`).join('') : '<div class="d-note">暂无记录</div>';
}
function restoreSQLHistory(index) {
  const context = dbContext;
  if (!context || !dbContextCurrent(context)) return;
  const query = readCommandHistory(dbHistoryKind(context.target.type), sqlHistoryScope(context))[index];
  if (query) { const input = document.getElementById('dbQ'); input.value = query; context.query = query; input.focus(); dbSyncSelectionState(); }
}
function removeDBHistory(index) {
  const context = dbContext;
  if (!context || !dbContextCurrent(context)) return;
  removeCommandHistory(dbHistoryKind(context.target.type), sqlHistoryScope(context), Number(index));
  renderSQLHistory(context);
}
function clearDBHistory() {
  const context = dbContext;
  if (!context || !dbContextCurrent(context)) return;
  clearCommandHistory(dbHistoryKind(context.target.type), sqlHistoryScope(context));
  renderSQLHistory(context);
}

function readDBFavorites() {
  try {
    const raw = JSON.parse(localStorage.getItem(dbFavoritesStorageKey()) || '[]');
    if (!Array.isArray(raw)) return [];
    return raw.filter(item => item && typeof item.id === 'string' && typeof item.name === 'string' && typeof item.type === 'string' && typeof item.query === 'string' && item.query.length <= 65536).slice(0, 200);
  } catch (_) { return []; }
}
function writeDBFavorites(list) {
  try {
    const key = dbFavoritesStorageKey();
    if (list.length) localStorage.setItem(key, JSON.stringify(list.slice(0, 200)));
    else localStorage.removeItem(key);
  } catch (_) {}
}
function renderDBFavorites(context = dbContext) {
  const panel = document.getElementById('dbSavedQueries'), box = document.getElementById('dbSavedQueriesList'), summary = document.getElementById('dbSavedQueriesSummary');
  if (!box || !context) return;
  const items = readDBFavorites().filter(item => item.type === context.target.type);
  if (panel) {
    panel.hidden = !items.length;
    if (!items.length) panel.open = false;
  }
  if (summary) summary.textContent = items.length ? `收藏的常用语句（${items.length}）` : '收藏的常用语句';
  box.innerHTML = items.length ? items.map(item => `<div class="command-history-item"><button type="button" class="command-history-pick" data-role-action="database.query" data-fav-id="${esc(item.id)}" title="${esc(item.query.slice(0, 400))}" onclick="applyDBFavorite(this.dataset.favId)"><strong>${esc(item.name)}</strong> <span class="d-note" style="margin:0 4px">[${esc(item.conn || dbTypeName(item.type))}]</span> ${esc(item.query.replace(/\s+/g, ' ').slice(0, 120))}</button><button type="button" class="command-history-del" data-role-action="database.query" data-fav-id="${esc(item.id)}" title="删除此收藏" aria-label="删除此收藏" onclick="removeDBFavorite(this.dataset.favId)">×</button></div>`).join('') : '<div class="d-note">暂无收藏语句</div>';
}
function addDBFavorite() {
  const context = dbContext;
  if (!dbRequireContext(context) || !dbCanRunConsole(context.target.type) || !document.getElementById('dbQ')) return;
  const query = document.getElementById('dbQ').value.trim();
  if (!query) { toast('请先输入要收藏的语句', true); return; }
  const defaultName = query.replace(/\s+/g, ' ').slice(0, 32);
  const rawName = prompt('输入收藏名称：', defaultName);
  if (rawName === null) return;
  const name = (rawName.trim() || defaultName).slice(0, 80);
  const entry = {
    id: 'fav_' + Date.now().toString(36) + '_' + Math.random().toString(36).slice(2, 7),
    name,
    type: context.target.type,
    conn: context.target.name,
    query,
    created_at: Date.now()
  };
  const rest = readDBFavorites().filter(item => !(item.type === entry.type && item.name === entry.name && item.query === entry.query));
  writeDBFavorites([entry, ...rest]);
  renderDBFavorites(context);
  const panel = document.getElementById('dbSavedQueries');
  if (panel) panel.open = true;
  toast('已收藏常用语句：' + name);
}
function applyDBFavorite(id) {
  const context = dbContext;
  if (!context || !dbContextCurrent(context)) return;
  const item = readDBFavorites().find(entry => entry.id === id && entry.type === context.target.type);
  if (!item) return;
  const input = document.getElementById('dbQ');
  if (!input) return;
  input.value = item.query;
  context.query = item.query;
  input.focus();
  dbSyncSelectionState();
}
function removeDBFavorite(id) {
  const context = dbContext;
  if (!context || !dbContextCurrent(context)) return;
  writeDBFavorites(readDBFavorites().filter(entry => entry.id !== id));
  renderDBFavorites(context);
}

function dbResultCardCloseHtml() {
  return '<button type="button" class="db-card-close" data-role-action="database.query" aria-label="关闭此结果" title="关闭此结果" onclick="closeDBResultCard(this)">×</button>';
}
function dbCleanupResultState(context, box) {
  if (!box.querySelector('[data-db-result-card]')) {
    Array.from(box.children).forEach(child => {
      if (!child.dataset.dbRunning && !child.querySelector('[data-db-running]')) child.remove();
    });
  }
  const cards = box.querySelectorAll('[data-db-result-card]');
  if (!cards.length) {
    context.rawResult = null;
    context.rawResults = [];
  } else if (Array.isArray(context.rawResults)) {
    const alive = new Set();
    cards.forEach(card => {
      if (card.dataset.rawIndex !== undefined) alive.add(Number(card.dataset.rawIndex));
    });
    for (let i = 0; i < context.rawResults.length; i++) {
      if (!alive.has(i)) context.rawResults[i] = null;
    }
  }
}
function closeDBResultCard(button) {
  const context = dbContext, box = document.getElementById('dbResult');
  if (!context || !box) return;
  const card = button && button.closest('[data-db-result-card]');
  if (card && !card.dataset.dbRunning) card.remove();
  dbCleanupResultState(context, box);
}
function clearDBResults() {
  const context = dbContext, box = document.getElementById('dbResult');
  if (!dbRequireContext(context) || !box) return;
  Array.from(box.children).forEach(child => {
    if (!child.dataset.dbRunning && !child.querySelector('[data-db-running]')) child.remove();
  });
  dbCleanupResultState(context, box);
}
function dbMatrixHtml(matrix) {
  return `<div class="table-scroll"><table><thead><tr>${matrix.columns.map(column => '<th>' + esc(column) + '</th>').join('')}</tr></thead><tbody>${matrix.rows.map(row => '<tr>' + row.map(value => `<td class="jar" style="max-width:260px" title="${esc(value === null ? 'NULL' : value)}">${value === null ? '<em>NULL</em>' : esc(value)}</td>`).join('') + '</tr>').join('')}</tbody></table></div>`;
}
function dbCSV(matrix) {
  const cell = value => {
    let text = value == null ? '' : String(value);
    if (/^[\s\uFEFF]*[=+@-]/.test(text) || /^[\t\r\n]/.test(text)) text = "'" + text;
    return '"' + text.replace(/"/g, '""') + '"';
  };
  return [matrix.columns, ...matrix.rows].map(row => row.map(cell).join(',')).join('\r\n');
}
function dbResultFor(kind, index = -1) { return dbContext && (kind === 'raw' ? index >= 0 ? dbContext.rawResults?.[index] : dbContext.rawResult : dbContext.dataResult); }
async function dbCopyResult(kind, index = -1) {
  const context = dbContext, result = dbResultFor(kind, index); if (!dbRequireContext(context) || !result) return;
  const text = dbCSV(result);
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) await navigator.clipboard.writeText(text);
    else { const input = document.createElement('textarea'); input.value = text; input.style.cssText = 'position:fixed;left:-10000px;top:0'; document.body.appendChild(input); input.select(); const ok = document.execCommand('copy'); input.remove(); if (!ok) throw new Error('浏览器未允许复制'); }
    toast('当前结果已复制（CSV）');
  } catch (e) { toast('复制失败：' + e.message + '，可改用导出 CSV。', true); }
}
function dbExportCSV(kind, index = -1) {
  const context = dbContext, result = dbResultFor(kind, index); if (!dbRequireContext(context) || !result) return;
  const url = URL.createObjectURL(new Blob(['\uFEFF' + dbCSV(result)], { type: 'text/csv;charset=utf-8' }));
  const link = document.createElement('a'); link.href = url; link.download = (context.target.name + '-' + (context.sql && context.sql.table || 'result') + (index >= 0 ? '-' + (index + 1) : '')).replace(/[\\/:*?"<>|\r\n]/g, '_') + '.csv';
  document.body.appendChild(link); link.click(); link.remove(); setTimeout(() => URL.revokeObjectURL(url), 1000);
}
function dbResultTools(kind, index = -1) { return `<div class="responsive-toolbar" style="margin:8px 0"><button onclick="dbCopyResult('${kind}',${index})">复制当前结果</button><button onclick="dbExportCSV('${kind}',${index})">导出当前页 CSV</button></div>`; }

// Same rules as splitSQLStatements in the Agent: only MySQL/MariaDB have #
// comments and backslash escapes, only PostgreSQL has $tag$ quotes, only SQL Server [names].
function dbSplitSQL(script, type = 'mysql') {
  const mysql = type === 'mysql' || type === 'mariadb', postgres = type === 'postgresql', sqlServer = type === 'sqlserver', word = /[\w$\u0080-￿]/;
  const statements = [];
  let part = '', quote = '', escapes = false, lineComment = false, blockComment = 0, hasSQL = false;
  const flush = () => { if (hasSQL) statements.push(part.trim()); part = ''; hasSQL = false; };
  for (let i = 0; i < script.length; i++) {
    const ch = script[i], next = script[i + 1] || '', before = script[i - 1] || '';
    if (quote) {
      part += ch;
      if (ch === '\\' && escapes && next) part += script[++i];
      else if (ch === quote) { if (next === quote) part += script[++i]; else quote = ''; }
      continue;
    }
    if (lineComment) { part += ch; if (ch === '\n') lineComment = false; continue; }
    if (blockComment) {
      part += ch;
      if (ch === '*' && next === '/') { part += script[++i]; blockComment--; }
      else if (ch === '/' && next === '*' && (postgres || sqlServer)) { part += script[++i]; blockComment++; }
      continue;
    }
    const dashes = ch === '-' && next === '-' && (!mysql || i === 0 || /\s/.test(before) || /\s/.test(script[i + 2] || ''));
    if (dashes || ch === '#' && mysql) { lineComment = true; part += ch; if (dashes) part += script[++i]; continue; }
    if (ch === '/' && next === '*') { blockComment = 1; part += ch + script[++i]; continue; }
    if (ch === ';') { flush(); continue; }
    if (ch === '$' && postgres && !(before && word.test(before))) {
      const tag = (/^\$(?:[A-Za-z_\u0080-￿][\w\u0080-￿]*)?\$/.exec(script.slice(i)) || [''])[0];
      if (tag) {
        const end = script.indexOf(tag, i + tag.length);
        if (end < 0) throw new Error(`SQL 中的 ${tag} 引号未闭合`);
        part += script.slice(i, end + tag.length); hasSQL = true; i = end + tag.length - 1;
        continue;
      }
    }
    if (ch === "'" || ch === '"' || ch === '`' && !sqlServer && !postgres) {
      quote = ch;
      escapes = mysql && ch !== '`' || postgres && ch === "'" && /[eE]/.test(before) && !(script[i - 2] && word.test(script[i - 2]));
    } else if (ch === '[' && sqlServer) { quote = ']'; escapes = false; }
    if (!/\s/.test(ch)) hasSQL = true;
    part += ch;
  }
  if (quote || blockComment) throw new Error('SQL 中的引号或注释未闭合');
  flush();
  return statements;
}

function dbMongoHasWriteStage(value) {
  if (!value || typeof value !== 'object') return false;
  if (Array.isArray(value)) return value.some(dbMongoHasWriteStage);
  for (const key of Object.keys(value)) {
    if (key === '$out' || key === '$merge' || dbMongoHasWriteStage(value[key])) return true;
  }
  return false;
}

function dbReadBalancedParens(text, startIndex) {
  if (text[startIndex] !== '(') return null;
  let depth = 0, brace = 0, bracket = 0, quote = '';
  for (let i = startIndex; i < text.length; i++) {
    const ch = text[i];
    if (quote) {
      if (ch === '\\') { i++; continue; }
      if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'") { quote = ch; continue; }
    if (ch === '(') depth++;
    else if (ch === ')') {
      depth--;
      if (depth === 0) return brace === 0 && bracket === 0 ? { args: text.slice(startIndex + 1, i), next: i + 1 } : null;
    } else if (ch === '{') brace++;
    else if (ch === '}') { if (--brace < 0) return null; }
    else if (ch === '[') bracket++;
    else if (ch === ']') { if (--bracket < 0) return null; }
  }
  return null;
}

function dbMongoNeedsConfirmation(query) {
  const trimmed = String(query || '').trim().replace(/;+\s*$/, '').trim();
  if (!trimmed) return true;
  if (trimmed.startsWith('{')) {
    try {
      const parsed = JSON.parse(trimmed);
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return true;
      const firstMatch = /^\{\s*"((?:\\.|[^"\\])*)"\s*:/.exec(trimmed);
      if (!firstMatch) return true;
      const firstKey = JSON.parse('"' + firstMatch[1] + '"');
      if (MONGO_READ_COMMANDS.has(firstKey)) return false;
      if (firstKey === 'aggregate') return dbMongoHasWriteStage(parsed.pipeline !== undefined ? parsed.pipeline : parsed);
      return true;
    } catch (_) { return true; }
  }
  if (/^show\s+(dbs|databases|collections|tables)$/i.test(trimmed)) return false;
  if (/^db\.getCollectionNames\s*\(\s*\)$/.test(trimmed)) return false;
  if (!trimmed.startsWith('db.')) return true;
  let chain = '';
  if (trimmed.startsWith('db.getCollection')) {
    const rest0 = trimmed.slice('db.getCollection'.length).trimStart();
    const paren = dbReadBalancedParens(rest0, 0);
    if (!paren) return true;
    const arg = paren.args.trim();
    if (!((arg.startsWith('"') && arg.endsWith('"')) || (arg.startsWith("'") && arg.endsWith("'"))) || arg.length < 3) return true;
    const after = rest0.slice(paren.next).trimStart();
    if (!after.startsWith('.')) return true;
    chain = after.slice(1).trimStart();
  } else {
    const rest0 = trimmed.slice(3);
    const openIdx = rest0.indexOf('(');
    if (openIdx <= 0) return true;
    const head = rest0.slice(0, openIdx);
    const dotIdx = head.lastIndexOf('.');
    if (dotIdx <= 0) return true;
    const coll = head.slice(0, dotIdx).trim();
    if (!coll || /[\s();{}[\]"']/.test(coll)) return true;
    chain = rest0.slice(dotIdx + 1).trimStart();
  }
  const calls = [];
  let cursor = chain;
  while (cursor.length) {
    const m = /^([A-Za-z_$][\w$]*)\s*/.exec(cursor);
    if (!m) return true;
    const name = m[1];
    const paren = dbReadBalancedParens(cursor, m[0].length);
    if (!paren) return true;
    calls.push(name);
    cursor = cursor.slice(paren.next).trimStart();
    if (cursor.length) {
      if (!cursor.startsWith('.')) return true;
      cursor = cursor.slice(1).trimStart();
      if (!cursor.length) return true;
    }
  }
  if (!calls.length) return true;
  if (calls[0] === 'find') return !calls.slice(1).every(m => m === 'sort' || m === 'limit' || m === 'skip');
  if (calls[0] === 'findOne' || calls[0] === 'count' || calls[0] === 'countDocuments') return calls.length !== 1;
  return true;
}

function dbQueryNeedsConfirmation(type, query) {
  if (type === 'redis') return /[\r\n]/.test(query) || !/^(GET|MGET|EXISTS|TYPE|TTL|PTTL|STRLEN|HGET|HGETALL|HMGET|HLEN|LRANGE|LLEN|SMEMBERS|SCARD|SISMEMBER|ZRANGE|ZRANGEBYSCORE|ZCARD|ZSCORE|SCAN|HSCAN|SSCAN|ZSCAN|PING|INFO|DBSIZE)\b/i.test(query);
  if (type === 'mongodb') return dbMongoNeedsConfirmation(query);
  const statement = query.replace(/^(?:\s|--[^\n]*(?:\n|$)|#[^\n]*(?:\n|$)|\/\*[\s\S]*?\*\/)+/, '');
  if (/^SELECT\b/i.test(statement) && /\bINTO\b/i.test(statement)) return true;
  if (/^EXPLAIN\s+ANALYZE\b/i.test(statement)) return true;
  return !/^(SELECT|SHOW|DESCRIBE|DESC|EXPLAIN)\b/i.test(statement);
}

function dbInvalidateSQLCount(sql) {
  if (!sql) return;
  sql.totalCount = null;
  sql.countTicket = (sql.countTicket || 0) + 1;
  sql.countBusy = false;
  if (dbContext && dbContext.sql === sql) {
    const totalEl = document.getElementById('dbTotalRows'), countBtn = document.getElementById('dbCountRowsBtn');
    if (totalEl) totalEl.textContent = '';
    if (countBtn) countBtn.disabled = dbWriteBusy.has(dbContext.target.key);
  }
}

function dbInvalidateDataReads(context, invalidateTokens = false) {
  context.readTicket++; context.dataEpoch = (context.dataEpoch || 0) + 1;
  context.redis.getTicket = (context.redis.getTicket || 0) + 1; context.redis.scanTicket = (context.redis.scanTicket || 0) + 1; context.redis.scanBusy = false;
  if (context.sql) {
    context.sql.countTicket = (context.sql.countTicket || 0) + 1;
    context.sql.countBusy = false;
    if (dbContextCurrent(context)) {
      const totalEl = document.getElementById('dbTotalRows'), countBtn = document.getElementById('dbCountRowsBtn');
      if (totalEl) totalEl.textContent = dbTotalRowsText(context.sql);
      if (countBtn) countBtn.disabled = dbWriteBusy.has(context.target.key);
    }
  }
  if (dbContextCurrent(context)) {
    [['dbTablesNote', '读取已暂停，请点击“刷新表”。'], ['dbSQLMessage', '读取已暂停，请刷新当前页。'], ['dbRedisMessage', '读取已取消，请重新扫描或查看键。']].forEach(([id, message]) => { const element = document.getElementById(id); if (element && element.textContent.startsWith('正在')) element.textContent = message; });
  }
  if (!invalidateTokens) return;
  if (context.sql) {
    dbInvalidateSQLCount(context.sql);
    context.sql.rows.forEach(row => { row.row_token = ''; row.read_only_reason = '命令执行后请刷新数据'; });
  }
  if (context.rowEditor) { context.rowEditor.token = ''; context.rowEditor.needsRead = true; context.rowEditor.message = '命令可能已修改数据库，草稿保留，请重新读取记录。'; }
  if (context.redisEditor) { context.redisEditor.token = ''; context.redisEditor.needsRead = true; context.redisEditor.message = '命令可能已修改数据库，草稿保留，请重新读取键。'; }
  if (dbContextCurrent(context)) { if (context.sql) dbRenderSQLRows(context); if (context.rowEditor) dbUpdateRowControls(context); if (context.redisEditor) dbUpdateRedisControls(context); }
}

function sqlPreviewText(s, limit = 2000) {
  if (s.length <= limit) return s;
  const cut = s.charCodeAt(limit - 1) >= 0xd800 && s.charCodeAt(limit - 1) <= 0xdbff ? limit - 1 : limit;
  return `${s.slice(0, cut)}…（共 ${s.length} 字符）`;
}

async function runDBQuery(useSelection = false) {
  const context = dbContext;
  // Running a query needs the query operation, not the one that changes data.
  if (!dbRequireContext(context) || !dbCanRunConsole(context.target.type) || !document.getElementById('dbQ')) return;
  if (!dbTargetMatches(context.target)) { toast('目标连接已变化，请重新打开后重试。', true); return; }
  const q = useSelection ? dbSelectedQueryText() : document.getElementById('dbQ').value.trim();
  if (!q) return;
  if ((typeof TextEncoder !== 'undefined' ? new TextEncoder().encode(q).length : q.length) > 1048576) { toast('SQL 命令长度不能超过 1 MiB', true); return; }
  if (context.rowEditor && context.rowEditor.busy || context.redisEditor && context.redisEditor.busy) { toast('请等待当前数据操作完成。', true); return; }
  const isSQL = dbIsSQL(context.target.type);
  let statements = [q];
  if (isSQL) {
    try { statements = dbSplitSQL(q, context.target.type); } catch (e) { toast(e.message, true); return; }
    if (!statements.length) { toast('请输入 SQL', true); return; }
  }
  const batch = isSQL && statements.length > 1;
  if (batch && statements.length > 200) { toast('一次最多执行 200 条 SQL', true); return; }
  if (batch && !nodes.find(node => node.id === context.target.node)?.sql_batch) { toast('多条 SQL 事务需要先升级目标 Agent', true); return; }
  const mayWrite = statements.some(statement => dbQueryNeedsConfirmation(context.target.type, statement));
  if (context.activeReadQueries && (mayWrite || batch || !isSQL)) { toast('请等待正在执行的只读 SQL 完成，再执行写入或事务', true); return; }
  if (mayWrite && !confirm(`在 ${context.target.label} 执行以下${!isSQL ? '命令' : batch ? statements.length + ' 条 SQL（同一事务，失败全部回滚）' : 'SQL'}？\n${sqlPreviewText(q)}\n命令控制台可以修改数据，请核对目标与条件。`)) return;
  if (!mayWrite && !batch && isSQL) return runDBReadQuery(context, q);
  dbInvalidateDataReads(context, mayWrite);
  const ticket = ++context.rawTicket, started = performance.now(); dbWriteBusy.add(context.target.key);
  document.getElementById('dbQueryRun').disabled = true;
  dbSyncSelectionState();
  const box = document.getElementById('dbResult');
  box.innerHTML = '<div class="d-note" data-db-running="1">执行中…</div>';
  try {
    const body = { query: q }; if (context.target.revision) body.expected = context.target.revision; if (batch) body.batch = true;
    rememberCommandHistory(dbHistoryKind(context.target.type), sqlHistoryScope(context), q); renderSQLHistory(context);
    const d = await api('POST', context.target.base + '/query', body);
    if (!dbContextCurrent(context) || ticket !== context.rawTicket || box !== document.getElementById('dbResult')) return;
    const elapsed = Math.round(performance.now() - started);
    if (batch) {
      if (!Array.isArray(d.results) || d.results.length !== statements.length) throw new Error('Agent 返回的批量 SQL 结果不完整，请核查事务状态');
      context.rawResults = d.results.map(result => result.columns ? { columns: result.columns, rows: result.rows || [] } : { columns: ['结果'], rows: [[result.text || JSON.stringify(result)]] });
      context.rawResult = context.rawResults.at(-1);
      box.innerHTML = `<div class="d-note">${d.results.length} 条 SQL 已提交 · 耗时 ${elapsed} ms</div>` + d.results.map((result, index) =>
        `<section class="card" data-db-result-card="1" data-raw-index="${index}" style="margin:8px 0;padding:10px"><div class="db-card-head"><strong>第 ${index + 1} 条</strong>${dbResultCardCloseHtml()}</div><pre style="white-space:pre-wrap;overflow-wrap:anywhere;margin:6px 0">${esc(sqlPreviewText(statements[index]))}</pre><div class="d-note">${result.columns ? context.rawResults[index].rows.length + ' 行' + (result.truncated ? '（结果已截断）' : '') : result.affected !== undefined ? '影响 ' + esc(result.affected) + ' 行' : '执行成功'}</div>${dbResultTools('raw', index)}${result.columns ? dbMatrixHtml(context.rawResults[index]) : textOutputHtml(result.text || JSON.stringify(result))}</section>`).join('');
    } else if (d.columns) {
      context.rawResults = [{ columns: d.columns, rows: d.rows || [] }];
      context.rawResult = context.rawResults[0];
      box.innerHTML = `<section class="card" data-db-result-card="1" data-raw-index="0" style="margin:8px 0;padding:10px"><div class="db-card-head"><strong>${esc(sqlPreviewText(q))}</strong>${dbResultCardCloseHtml()}</div><div class="d-note">${context.rawResult.rows.length} 行${d.truncated ? '（结果已截断）' : ''} · 耗时 ${elapsed} ms</div>${dbResultTools('raw', 0)}${dbMatrixHtml(context.rawResult)}</section>`;
    } else {
      context.rawResults = [{ columns: ['结果'], rows: [[d.text || JSON.stringify(d)]] }];
      context.rawResult = context.rawResults[0];
      box.innerHTML = `<section class="card" data-db-result-card="1" data-raw-index="0" style="margin:8px 0;padding:10px"><div class="db-card-head"><strong>${esc(sqlPreviewText(q))}</strong>${dbResultCardCloseHtml()}</div><div class="d-note">${d.affected !== undefined ? '影响 ' + esc(d.affected) + ' 行 · ' : ''}耗时 ${elapsed} ms</div>${dbResultTools('raw', 0)}${textOutputHtml(d.text || JSON.stringify(d))}</section>`;
    }
  } catch (e) {
    if (dbContextCurrent(context) && ticket === context.rawTicket) {
      context.rawResult = null; context.rawResults = [];
      box.innerHTML = `<section class="card" data-db-result-card="1" style="margin:8px 0;padding:10px"><div class="db-card-head"><strong>${esc(sqlPreviewText(q))}</strong>${dbResultCardCloseHtml()}</div>${textOutputHtml(e.message, true)}</section>`;
    }
  }
  finally {
    dbWriteBusy.delete(context.target.key);
    dbInvalidateDataReads(context, mayWrite);
    if (dbContextCurrent(context)) {
      const runBtn = document.getElementById('dbQueryRun');
      if (runBtn) runBtn.disabled = false;
      dbSyncSelectionState();
    }
  }
}

async function runDBReadQuery(context, query) {
  if (dbWriteBusy.has(context.target.key)) { toast('该连接已有写入或事务正在执行', true); return; }
  if (context.activeReadQueries >= 64) { toast('同时最多执行 64 条只读 SQL', true); return; }
  const box = document.getElementById('dbResult');
  if (!box) return;
  const heading = esc(sqlPreviewText(query));
  const card = document.createElement('section');
  card.className = 'card';
  card.dataset.dbResultCard = '1';
  card.dataset.dbRunning = '1';
  card.style.cssText = 'margin:8px 0;padding:10px';
  card.innerHTML = `<strong>${heading}</strong><div class="d-note">执行中…</div>`;
  box.prepend(card);
  context.activeReadQueries++;
  const updateCount = () => { if (dbContextCurrent(context)) { const count = document.getElementById('dbReadActive'); if (count) count.textContent = `并行查询 ${context.activeReadQueries}/64`; } };
  updateCount();
  const started = performance.now();
  try {
    const body = {query}; if (context.target.revision) body.expected = context.target.revision;
    rememberCommandHistory(dbHistoryKind(context.target.type), sqlHistoryScope(context), query); renderSQLHistory(context);
    const result = await api('POST', context.target.base + '/query', body);
    if (!dbContextCurrent(context) || !card.isConnected) return;
    const data = result.columns ? {columns:result.columns, rows:result.rows || []} : {columns:['结果'], rows:[[result.text || JSON.stringify(result)]]};
    const index = context.rawResults.push(data) - 1;
    context.rawResult = data;
    delete card.dataset.dbRunning;
    card.dataset.rawIndex = String(index);
    const elapsed = Math.round(performance.now() - started);
    card.innerHTML = `<div class="db-card-head"><strong>${heading}</strong>${dbResultCardCloseHtml()}</div><div class="d-note">${result.columns ? data.rows.length + ' 行' + (result.truncated ? '（结果已截断）' : '') : '执行成功'} · 耗时 ${elapsed} ms</div>${dbResultTools('raw', index)}${result.columns ? dbMatrixHtml(data) : textOutputHtml(result.text || JSON.stringify(result))}`;
  } catch (error) {
    delete card.dataset.dbRunning;
    if (dbContextCurrent(context) && card.isConnected) card.innerHTML = `<div class="db-card-head"><strong>${heading}</strong>${dbResultCardCloseHtml()}</div>${textOutputHtml(error.message, true)}`;
  } finally {
    delete card.dataset.dbRunning;
    context.activeReadQueries--;
    updateCount();
  }
}

// Structured data operations keep connection revisions and one-use row/key tokens
// outside the DOM. Database values remain strings or explicit nulls end to end.
async function dbDataRead(context, values) {
  if (!dbRequireContext(context) || !context.capable || !context.target.revision) throw new Error('请重新读取连接信息，或升级 Agent 后再使用可视化数据管理。');
  const query = new URLSearchParams({ expected: context.target.revision });
  Object.keys(values).forEach(key => { if (values[key] !== undefined) query.set(key, String(values[key])); });
  const epoch = context.dataEpoch || 0, result = await api('GET', context.target.base + '/data?' + query);
  if (epoch !== (context.dataEpoch || 0)) { const error = new Error('数据已变化，请重新读取；草稿保留。'); error.staleDBRead = true; throw error; }
  if (result && result.expected && result.expected !== context.target.revision) throw new Error('连接配置已变化，请重新打开连接。');
  return result || {};
}

async function dbDataWrite(context, values) {
  if (!dbRequireContext(context, true) || !context.capable || !context.target.revision) throw new Error('当前连接不能执行可视化写入，请重新打开或升级 Agent。');
  dbInvalidateDataReads(context); dbWriteBusy.add(context.target.key);
  try { return await api('POST', context.target.base + '/data', { ...values, expected: context.target.revision }); }
  finally { dbWriteBusy.delete(context.target.key); dbInvalidateDataReads(context); }
}

function dbInitData(context) {
  const pane = document.getElementById('dbDataPane');
  if (!context.target.revision) { pane.innerHTML = '<div class="d-note">尚未读取到连接版本，请刷新连接列表后重新打开。</div>'; return; }
  if (context.target.type === 'redis') { dbInitRedis(context); return; }
  pane.innerHTML = `<div class="responsive-toolbar" style="margin-bottom:8px"><input id="dbTableFilter" type="search" placeholder="搜索表名…" aria-label="搜索表名" oninput="dbFilterTableOptions()" style="width:150px;max-width:100%;min-width:0"><label style="flex:1 1 180px;min-width:0">表 <select id="dbTableSelect" onchange="dbChooseTable(this.value)" style="width:100%;max-width:100%"></select></label><button type="button" onclick="dbLoadTables()">刷新表</button><button id="dbTableToConsoleBtn" type="button" data-role-action="database.query" onclick="dbTableToConsole()" disabled>带入控制台</button></div>
    <div id="dbTablesNote" class="d-note"></div><div id="dbSQLControls"></div><div id="dbSQLMessage" role="status" class="d-note"></div><div id="dbSQLRows"></div><div id="dbRowEditor"></div>`;
  dbLoadTables();
}

function dbSyncTableToolbar(context = dbContext) {
  const btn = document.getElementById('dbTableToConsoleBtn');
  if (!btn || !context) return;
  btn.disabled = !dbCanRunConsole(context.target.type) || !(context.sql && context.sql.table);
}

function dbFilterTableOptions() {
  const context = dbContext;
  if (!context || !dbContextCurrent(context)) return;
  const select = document.getElementById('dbTableSelect'), filterInput = document.getElementById('dbTableFilter'), note = document.getElementById('dbTablesNote');
  if (!select) return;
  const tables = Array.isArray(context.tables) ? context.tables : [];
  const kw = filterInput ? filterInput.value.trim().toLowerCase() : '';
  const currentName = context.sql && context.sql.table || '';
  const matched = kw ? tables.filter(item => item.name.toLowerCase().includes(kw)) : tables;
  const currentEntry = currentName && kw && !matched.some(item => item.name === currentName) ? tables.find(item => item.name === currentName) : null;
  let html = '<option value="">选择表…</option>';
  if (currentEntry) {
    html += `<option value="${esc(currentEntry.name)}">${esc(currentEntry.name)}${currentEntry.type ? ' · ' + esc(currentEntry.type) : ''}（当前已选）</option>`;
  }
  if (!matched.length && kw) {
    html += `<option value="" disabled>无匹配表（共 ${tables.length} 个）</option>`;
  } else {
    html += matched.map(table => `<option value="${esc(table.name)}">${esc(table.name)}${table.type ? ' · ' + esc(table.type) : ''}</option>`).join('');
  }
  select.innerHTML = html;
  if (currentName && (currentEntry || matched.some(item => item.name === currentName))) select.value = currentName;
  if (note && context.tablesLoadedNote !== undefined) {
    note.textContent = kw ? `搜索匹配 ${matched.length} / ${tables.length} 个表/视图` : context.tablesLoadedNote;
  }
  dbSyncTableToolbar(context);
}

function dbQuoteSQLIdentifier(type, name) {
  const text = String(name == null ? '' : name);
  if (type === 'mysql' || type === 'mariadb') return '`' + text.replace(/`/g, '``') + '`';
  if (type === 'sqlserver') return '[' + text.replace(/]/g, ']]') + ']';
  return '"' + text.replace(/"/g, '""') + '"';
}

function dbDefaultTableSelectSQL(type, table) {
  const ident = dbQuoteSQLIdentifier(type, table);
  if (type === 'sqlserver') return `SELECT TOP 50 * FROM ${ident}`;
  if (type === 'oracle') return `SELECT * FROM ${ident} WHERE ROWNUM <= 50`;
  return `SELECT * FROM ${ident} LIMIT 50`;
}

function dbTableToConsole() {
  const context = dbContext;
  if (!dbRequireContext(context) || !dbCanRunConsole(context.target.type) || !context.sql || !context.sql.table) return;
  const sqlText = dbDefaultTableSelectSQL(context.target.type, context.sql.table);
  const input = document.getElementById('dbQ');
  if (!input) return;
  input.value = sqlText;
  context.query = sqlText;
  dbSelectTab('console');
  input.focus();
  dbSyncSelectionState();
}

async function dbLoadTables() {
  const context = dbContext;
  if (!dbRequireContext(context)) return;
  const ticket = ++context.readTicket;
  document.getElementById('dbTablesNote').textContent = '正在读取表列表…';
  try {
    const result = await dbDataRead(context, { op: 'tables' });
    if (!dbContextCurrent(context) || ticket !== context.readTicket) return;
    context.tables = result.tables || [];
    context.tablesLoadedNote = context.tables.length ? '共读取 ' + context.tables.length + ' 个表/视图' + (result.has_more || result.limited ? '（列表已截断，最多 1000 个；下拉仅包含已返回的表）' : '') : '当前连接下没有可浏览的表';
    dbFilterTableOptions();
    const select = document.getElementById('dbTableSelect');
    const table = context.sql && context.tables.some(item => item.name === context.sql.table) ? context.sql.table : context.tables[0] && context.tables[0].name;
    if (table) { select.value = table; await dbChooseTable(table); }
    else dbSyncTableToolbar(context);
  } catch (e) { if (dbContextCurrent(context) && ticket === context.readTicket) document.getElementById('dbTablesNote').textContent = '读取表失败：' + e.message; }
}

async function dbChooseTable(table) {
  const context = dbContext;
  if (!dbRequireContext(context) || dbWriteBusy.has(context.target.key) || !(context.tables || []).some(item => item.name === table)) return;
  const sql = context.sql = { table, columns: [], primary_key: [], rows: [], offset: 0, limit: 50, next: 0, has_more: false, history: [], filterRows: [{ column: '', op: 'eq', value: '' }], filters: [], filter_column: '', filter_op: 'eq', filter_value: '', sort_column: '', sort_desc: false, read_only_reason: '', totalCount: null, countBusy: false };
  dbRenderIdentity(context);
  dbFilterTableOptions();
  dbSyncTableToolbar(context);
  context.rowEditor = context.sqlDrafts.get(table) || null;
  const ticket = ++context.readTicket;
  document.getElementById('dbSQLMessage').textContent = '正在读取列结构与数据…';
  document.getElementById('dbSQLControls').innerHTML = ''; document.getElementById('dbSQLRows').innerHTML = ''; document.getElementById('dbRowEditor').innerHTML = '';
  try {
    const [schema, data] = await Promise.all([dbDataRead(context, { op: 'schema', table }), dbDataRead(context, { op: 'rows', table, limit: 50, offset: 0 })]);
    if (!dbContextCurrent(context) || context.sql !== sql || ticket !== context.readTicket) return;
    Object.assign(sql, schema); dbApplySQLRows(sql, data); dbRenderSQLControls(context); dbRenderSQLRows(context); dbRenderRowEditor(context);
    document.getElementById('dbSQLMessage').textContent = '';
  } catch (e) { if (dbContextCurrent(context) && context.sql === sql) document.getElementById('dbSQLMessage').textContent = '读取失败：' + e.message; }
}

function dbApplySQLRows(sql, data) {
  if (Array.isArray(data.columns)) sql.columns = data.columns;
  if (Array.isArray(data.primary_key)) sql.primary_key = data.primary_key;
  if (typeof data.read_only_reason === 'string') sql.read_only_reason = data.read_only_reason;
  sql.rows = data.rows || []; sql.offset = Number(data.offset) || 0; sql.limit = Number(data.limit) || sql.limit;
  sql.has_more = !!data.has_more;
  sql.next = Number.isSafeInteger(data.next_offset) ? data.next_offset : sql.offset + sql.rows.length;
}

function dbRenderSQLFilterRows(context = dbContext) {
  const wrap = document.getElementById('dbFilterRows');
  if (!wrap || !context || !context.sql) return;
  const sql = context.sql, v2 = dbNodeHasDataV2(context);
  const ops = v2 ? DB_FILTER_OPS_V2 : DB_FILTER_OPS_V1;
  const colOptions = sql.columns.map(column => `<option value="${esc(column.name)}">${esc(column.name)}</option>`).join('');
  const opOptions = ops.map(([val, label]) => `<option value="${val}">${label}</option>`).join('');
  const rows = Array.isArray(sql.filterRows) && sql.filterRows.length ? sql.filterRows : [{ column: '', op: 'eq', value: '' }];
  const visibleRows = v2 ? rows.slice(0, 8) : [rows[0]];
  wrap.innerHTML = visibleRows.map((row, idx) => `<div class="db-filter-row" data-filter-idx="${idx}">
    <div><label>${idx === 0 ? '筛选列' : '且（AND）筛选列'}</label><select ${idx === 0 ? 'id="dbFilterColumn"' : ''} data-filter-field="column" style="width:100%"><option value="">不筛选</option>${colOptions}</select></div>
    <div><label>条件</label><select ${idx === 0 ? 'id="dbFilterOp"' : ''} data-filter-field="op" onchange="dbFilterOpChanged(this)" style="width:100%">${opOptions}</select></div>
    <div><label>筛选值（原样字符串）</label><input ${idx === 0 ? 'id="dbFilterValue"' : ''} data-filter-field="value" onkeydown="if(event.key==='Enter'&&!event.isComposing){event.preventDefault();dbSearchSQL()}"></div>
    <div>${idx > 0 ? `<button type="button" data-role-action="" onclick="dbRemoveFilterRow(${idx})">移除</button>` : ''}</div>
  </div>`).join('');
  Array.from(wrap.querySelectorAll('.db-filter-row')).forEach((rowEl, idx) => {
    const item = visibleRows[idx] || { column: '', op: 'eq', value: '' };
    const colSel = rowEl.querySelector('[data-filter-field="column"]');
    const opSel = rowEl.querySelector('[data-filter-field="op"]');
    const valInput = rowEl.querySelector('[data-filter-field="value"]');
    if (colSel) colSel.value = item.column || '';
    const validOp = ops.some(([val]) => val === item.op) ? item.op : 'eq';
    if (opSel) opSel.value = validOp;
    if (valInput) {
      valInput.value = item.value || '';
      valInput.disabled = validOp === 'is_null' || validOp === 'not_null';
    }
  });
  const addBtn = document.getElementById('dbAddFilterBtn');
  if (addBtn) {
    addBtn.hidden = !v2;
    addBtn.disabled = visibleRows.length >= 8;
  }
}

function dbFilterOpChanged(select) {
  const rowEl = select && select.closest('.db-filter-row');
  const valInput = rowEl && rowEl.querySelector('[data-filter-field="value"]');
  if (!valInput) return;
  const isNullOp = select.value === 'is_null' || select.value === 'not_null';
  valInput.disabled = isNullOp;
}

function dbReadFilterRowsFromDOM() {
  const rows = Array.from(document.querySelectorAll('#dbFilterRows .db-filter-row'));
  if (!rows.length) {
    const col = document.getElementById('dbFilterColumn');
    if (!col) return [{ column: '', op: 'eq', value: '' }];
    return [{
      column: col.value,
      op: document.getElementById('dbFilterOp')?.value || 'eq',
      value: document.getElementById('dbFilterValue')?.value || ''
    }];
  }
  return rows.map(row => ({
    column: row.querySelector('[data-filter-field="column"]')?.value || '',
    op: row.querySelector('[data-filter-field="op"]')?.value || 'eq',
    value: row.querySelector('[data-filter-field="value"]')?.value || ''
  }));
}

function dbAddFilterRow() {
  const context = dbContext;
  if (!dbRequireContext(context) || !context.sql || !dbNodeHasDataV2(context)) return;
  const rows = dbReadFilterRowsFromDOM();
  if (rows.length >= 8) return;
  rows.push({ column: '', op: 'eq', value: '' });
  context.sql.filterRows = rows;
  dbRenderSQLFilterRows(context);
}

function dbRemoveFilterRow(index) {
  const context = dbContext;
  if (!dbRequireContext(context) || !context.sql) return;
  const rows = dbReadFilterRowsFromDOM();
  if (index <= 0 || index >= rows.length) return;
  rows.splice(index, 1);
  context.sql.filterRows = rows.length ? rows : [{ column: '', op: 'eq', value: '' }];
  dbRenderSQLFilterRows(context);
}

function dbRenderSQLControls(context) {
  const sql = context.sql, v2 = dbNodeHasDataV2(context), options = sql.columns.map(column => `<option value="${esc(column.name)}">${esc(column.name)}</option>`).join('');
  document.getElementById('dbSQLControls').innerHTML = `<details style="margin:8px 0"><summary>列结构（${sql.columns.length} 列）</summary><div class="table-scroll"><table><thead><tr><th>列</th><th>类型</th><th>允许 NULL</th><th>主键</th><th>默认 / 生成</th></tr></thead><tbody>${sql.columns.map(column => `<tr><td>${esc(column.name)}</td><td>${esc(column.data_type)}</td><td>${column.nullable ? '是' : '否'}</td><td>${column.primary_key ? '是' : ''}</td><td>${column.generated ? '生成列' : column.has_default ? '有默认值' : ''}</td></tr>`).join('')}</tbody></table></div></details>
    <div id="dbFilterRows" class="db-filter-list"></div>
    <div class="responsive-toolbar" style="margin-bottom:8px"><button id="dbAddFilterBtn" type="button" data-role-action="" onclick="dbAddFilterRow()" ${v2 ? '' : 'hidden'}>＋ 添加条件</button><label>排序列 <select id="dbSortColumn"><option value="">默认</option>${options}</select></label><label style="display:inline-flex;align-items:center;gap:4px"><input id="dbSortDesc" type="checkbox" style="width:auto"> 降序</label></div>
    <div class="responsive-toolbar"><label>每页 <select id="dbPageLimit"><option>25</option><option selected>50</option><option>100</option></select></label><button type="button" onclick="dbSearchSQL()">查询数据</button><button id="dbResetFilterBtn" type="button" data-role-action="" onclick="dbResetSQLFilters()">重置筛选</button><button type="button" onclick="dbReloadSQLRows()">刷新当前页</button>${dbCanWriteData() ? `<button id="dbInsertRowBtn" onclick="dbOpenRowEditor(-1)" ${sql.read_only_reason ? 'disabled' : ''}>新增行</button>` : ''}</div>`;
  dbRenderSQLFilterRows(context);
  const sortCol = document.getElementById('dbSortColumn'), sortDesc = document.getElementById('dbSortDesc'), pageLimit = document.getElementById('dbPageLimit');
  if (sortCol) sortCol.value = sql.sort_column || '';
  if (sortDesc) sortDesc.checked = !!sql.sort_desc;
  if (pageLimit) pageLimit.value = String(sql.limit || 50);
}

function dbTotalRowsText(sql) {
  if (!sql) return '';
  if (sql.countBusy) return '正在统计…';
  if (sql.totalCount == null) return '';
  const pages = Math.max(1, Math.ceil(Number(sql.totalCount) / (sql.limit || 50)));
  return `共 ${sql.totalCount} 行（共 ${pages} 页）`;
}

function dbRenderSQLRows(context) {
  const sql = context.sql, v2 = dbNodeHasDataV2(context), writable = dbCanWriteData() && !sql.read_only_reason && (sql.primary_key || []).length > 0;
  const insert = document.getElementById('dbInsertRowBtn'); if (insert) insert.disabled = !dbCanWriteData() || !!sql.read_only_reason || dbWriteBusy.has(context.target.key);
  context.dataResult = { columns: sql.columns.map(column => column.name), rows: sql.rows.map(row => sql.columns.map(column => row.values[column.name])) };
  const rows = sql.rows.map((row, index) => `<tr>${sql.columns.map(column => { const value = row.values[column.name]; return `<td class="jar" style="max-width:260px" title="${esc(value === null ? 'NULL' : value)}">${value === null ? '<em>NULL</em>' : value === '' ? '<span class="d-note">空字符串</span>' : esc(value)}</td>`; }).join('')}<td>${writable && row.row_token && !row.read_only_reason && !row.truncated ? `<button data-db-row="${index}" onclick="dbOpenRowEditor(Number(this.dataset.dbRow))">编辑</button><button class="danger" data-db-row="${index}" onclick="dbDeleteSQLRow(Number(this.dataset.dbRow))">删除</button>` : `<span class="d-note">${esc(row.read_only_reason || sql.read_only_reason || '只读')}</span>`}</td></tr>`).join('');
  document.getElementById('dbSQLRows').innerHTML = `${sql.read_only_reason ? '<div class="d-note" style="color:var(--warn)">' + esc(sql.read_only_reason) + '</div>' : ''}${dbResultTools('data')}<div class="table-scroll"><table id="dbDataTable"><thead><tr>${sql.columns.map(column => '<th>' + esc(column.name) + '</th>').join('')}<th>操作</th></tr></thead><tbody>${rows || '<tr><td colspan="' + (sql.columns.length + 1) + '">当前页没有数据</td></tr>'}</tbody></table></div>
    <div class="responsive-toolbar" style="margin:8px 0"><button id="dbPrevPage" onclick="dbSQLPage(-1)" ${sql.history.length ? '' : 'disabled'}>上一页</button><button id="dbNextPage" onclick="dbSQLPage(1)" ${sql.has_more && sql.next > sql.offset ? '' : 'disabled'}>下一页</button><span class="d-note" style="margin:0">从第 ${sql.offset + 1} 行开始，本页 ${sql.rows.length} 行${sql.has_more ? '，还有更多' : ''}</span><button id="dbCountRowsBtn" type="button" data-role-action="" onclick="dbCountSQLRows()" ${v2 ? '' : 'hidden'} ${sql.countBusy || dbWriteBusy.has(context.target.key) ? 'disabled' : ''}>统计总行数</button><span id="dbTotalRows" class="d-note" style="margin:0">${esc(dbTotalRowsText(sql))}</span></div>`;
}

function dbBuildSQLFilterParams(sql, v2) {
  const active = Array.isArray(sql.filters) ? sql.filters.filter(item => item && item.column)
    : sql.filter_column ? [{ column: sql.filter_column, op: sql.filter_op || 'eq', value: sql.filter_value || '' }] : [];
  if (!active.length) return {};
  if (active.length === 1 && (!v2 || LEGACY_DB_FILTER_OPS.has(active[0].op))) {
    const single = active[0];
    const isNullOp = single.op === 'is_null' || single.op === 'not_null';
    return {
      filter_column: single.column,
      filter_op: single.op,
      filter_value: isNullOp ? '' : single.value
    };
  }
  return {
    filters: JSON.stringify(active.map(item => {
      const isNullOp = item.op === 'is_null' || item.op === 'not_null';
      return isNullOp ? { column: item.column, op: item.op } : { column: item.column, op: item.op, value: item.value };
    }))
  };
}

async function dbLoadSQLRows(context, offset) {
  if (!dbRequireContext(context) || !context.sql || dbWriteBusy.has(context.target.key)) return false;
  const sql = context.sql, ticket = ++context.readTicket, started = performance.now();
  document.getElementById('dbSQLMessage').textContent = '正在查询…';
  try {
    const query = { op: 'rows', table: sql.table, offset, limit: sql.limit, sort_column: sql.sort_column, sort_desc: sql.sort_desc, ...dbBuildSQLFilterParams(sql, dbNodeHasDataV2(context)) };
    const data = await dbDataRead(context, query);
    if (!dbContextCurrent(context) || context.sql !== sql || ticket !== context.readTicket) return false;
    dbApplySQLRows(sql, data); dbRenderSQLRows(context);
    document.getElementById('dbSQLMessage').textContent = '耗时 ' + Math.round(performance.now() - started) + ' ms';
    return true;
  } catch (e) { if (dbContextCurrent(context) && context.sql === sql && ticket === context.readTicket) document.getElementById('dbSQLMessage').textContent = '查询失败：' + e.message; return false; }
}

async function dbCountSQLRows() {
  const context = dbContext;
  if (!dbRequireContext(context) || !context.sql || !dbNodeHasDataV2(context) || context.sql.countBusy || dbWriteBusy.has(context.target.key)) return;
  const sql = context.sql, countTicket = sql.countTicket = (sql.countTicket || 0) + 1;
  sql.countBusy = true;
  const btn = document.getElementById('dbCountRowsBtn'), out = document.getElementById('dbTotalRows');
  if (btn) btn.disabled = true;
  if (out) out.textContent = '正在统计…';
  try {
    const query = { op: 'count', table: sql.table, ...dbBuildSQLFilterParams(sql, true) };
    const result = await dbDataRead(context, query);
    if (!dbContextCurrent(context) || context.sql !== sql || sql.countTicket !== countTicket) return;
    sql.totalCount = result && result.total !== undefined ? String(result.total) : '0';
    sql.countBusy = false;
    const totalEl = document.getElementById('dbTotalRows'), countBtn = document.getElementById('dbCountRowsBtn');
    if (totalEl) totalEl.textContent = dbTotalRowsText(sql);
    if (countBtn) countBtn.disabled = false;
  } catch (e) {
    if (!dbContextCurrent(context) || context.sql !== sql || sql.countTicket !== countTicket) return;
    sql.countBusy = false;
    const totalEl = document.getElementById('dbTotalRows'), countBtn = document.getElementById('dbCountRowsBtn');
    if (countBtn) countBtn.disabled = false;
    if (!e.staleDBRead && totalEl) totalEl.textContent = '统计失败：' + e.message;
  }
}

function dbSearchSQL() {
  const context = dbContext; if (!dbRequireContext(context) || !context.sql || dbWriteBusy.has(context.target.key)) return;
  const filterRows = dbReadFilterRowsFromDOM();
  const activeFilters = filterRows.filter(item => item.column);
  const first = activeFilters[0] || { column: '', op: 'eq', value: '' };
  Object.assign(context.sql, {
    filterRows,
    filters: activeFilters,
    filter_column: first.column,
    filter_op: first.op,
    filter_value: first.op === 'is_null' || first.op === 'not_null' ? '' : first.value,
    sort_column: document.getElementById('dbSortColumn').value,
    sort_desc: document.getElementById('dbSortDesc').checked,
    limit: Number(document.getElementById('dbPageLimit').value),
    history: []
  });
  dbInvalidateSQLCount(context.sql);
  dbLoadSQLRows(context, 0);
}

function dbResetSQLFilters() {
  const context = dbContext;
  if (!dbRequireContext(context) || !context.sql || dbWriteBusy.has(context.target.key)) return;
  const limitEl = document.getElementById('dbPageLimit');
  const limit = limitEl ? Number(limitEl.value) || context.sql.limit : context.sql.limit;
  Object.assign(context.sql, {
    filterRows: [{ column: '', op: 'eq', value: '' }],
    filters: [],
    filter_column: '',
    filter_op: 'eq',
    filter_value: '',
    sort_column: '',
    sort_desc: false,
    limit,
    history: []
  });
  dbInvalidateSQLCount(context.sql);
  dbRenderSQLControls(context);
  dbLoadSQLRows(context, 0);
}
function dbReloadSQLRows() { if (dbContext && dbContext.sql) return dbLoadSQLRows(dbContext, dbContext.sql.offset); }
async function dbSQLPage(direction) {
  const context = dbContext; if (!dbRequireContext(context) || !context.sql || dbWriteBusy.has(context.target.key)) return;
  const sql = context.sql;
  const history = sql.history.slice();
  if (direction > 0 && sql.has_more && sql.next > sql.offset) { const previous = sql.offset; if (await dbLoadSQLRows(context, sql.next)) sql.history = history.concat(previous); }
  else if (direction < 0 && history.length) { if (await dbLoadSQLRows(context, history[history.length - 1])) sql.history = history.slice(0, -1); }
  if (dbContextCurrent(context) && context.sql === sql) dbRenderSQLRows(context);
}

function dbOpenRowEditor(index) {
  const context = dbContext; if (!dbRequireContext(context, true) || !context.sql || context.sql.read_only_reason) return;
  const sql = context.sql, row = index >= 0 ? sql.rows[index] : null;
  if (index >= 0 && (!row || !row.row_token || row.read_only_reason || row.truncated || !(sql.primary_key || []).length)) return;
  const editor = { mode: row ? 'update' : 'insert', table: sql.table, columns: sql.columns, primary_key: sql.primary_key || [], original: row ? { ...row.values } : {}, token: row && row.row_token || '', fields: Object.create(null), busy: false, needsRead: false, message: '' };
  sql.columns.forEach(column => { editor.fields[column.name] = { include: !row && !column.has_default && !column.nullable && !column.generated && column.writable !== false, isNull: !!row && row.values[column.name] === null, value: row && row.values[column.name] != null ? String(row.values[column.name]) : '' }; });
  context.rowEditor = editor; context.sqlDrafts.set(sql.table, editor); dbRenderRowEditor(context);
  dbRevealEditor('dbRowEditor');
}

function dbRevealEditor(id, selector) {
  const wrap = document.getElementById(id); if (!wrap) return;
  wrap.scrollIntoView({ block: 'start' });
  const input = selector ? wrap.querySelector(selector) : wrap.querySelector('textarea:not(:disabled):not([readonly])') || wrap.querySelector('input:not(:disabled):not([readonly]),select:not(:disabled)');
  if (input) input.focus({ preventScroll: true });
}

function dbRowColumnWritable(editor, column) { return !column.generated && column.writable !== false && !(editor.mode === 'update' && (column.primary_key || editor.primary_key.includes(column.name))); }
function dbRenderRowEditor(context) {
  const editor = context.rowEditor, wrap = document.getElementById('dbRowEditor');
  if (!editor || !context.sql || editor.table !== context.sql.table) { wrap.innerHTML = ''; return; }
  wrap.innerHTML = `<div class="card" style="margin-top:12px"><h3>${editor.mode === 'insert' ? '新增行' : '编辑行'} · ${esc(editor.table)}</h3><div class="d-note">仅勾选的列会提交；未勾选表示使用数据库默认值或保持原值。NULL 与空字符串分别处理，数字也按原样字符串提交。${context.target.type === 'oracle' ? ' Oracle 会将空字符串视为 NULL。' : ''}</div>
    <fieldset id="dbRowFields" style="border:0">${editor.columns.map((column, index) => `<div style="margin:10px 0"><label style="display:block;overflow-wrap:anywhere">${esc(column.name)} · ${esc(column.data_type)}${column.primary_key ? ' · 主键' : ''}${column.generated ? ' · 生成列' : ''}</label>
      ${dbRowColumnWritable(editor, column) ? `<label><input type="checkbox" data-row-col="${index}" data-row-field="include" onchange="dbRowFieldChanged(this)"> ${editor.mode === 'insert' ? '填写' : '修改'}</label> <label><input type="checkbox" data-row-col="${index}" data-row-field="null" onchange="dbRowFieldChanged(this)" ${column.nullable ? '' : 'disabled'}> NULL</label><textarea rows="2" data-row-col="${index}" data-row-field="value" oninput="dbRowFieldChanged(this)" style="display:block;width:100%;margin-top:4px"></textarea>` : `<div class="d-note" style="white-space:pre-wrap">${esc(editor.original[column.name] == null ? 'NULL / 数据库生成' : editor.original[column.name])}（只读）</div>`}</div>`).join('')}</fieldset>
    <div class="responsive-toolbar"><button id="dbSaveRowBtn" class="primary" onclick="dbSaveSQLRow()">保存</button><button id="dbReloadRowBtn" onclick="dbReloadSQLDraft()">重新读取记录</button><button onclick="dbCloseRowEditor()">取消</button></div><div id="dbRowMessage" class="d-note" role="status" style="white-space:pre-wrap;margin-top:8px"></div></div>`;
  editor.columns.forEach((column, index) => {
    const field = editor.fields[column.name], include = wrap.querySelector('[data-row-col="' + index + '"][data-row-field="include"]');
    if (!include) return;
    include.checked = field.include; wrap.querySelector('[data-row-col="' + index + '"][data-row-field="null"]').checked = field.isNull;
    wrap.querySelector('[data-row-col="' + index + '"][data-row-field="value"]').value = field.value;
  });
  dbUpdateRowControls(context);
}
function dbRowFieldChanged(input) {
  const context = dbContext, editor = context && context.rowEditor; if (!editor || editor.busy) return;
  const column = editor.columns[Number(input.dataset.rowCol)]; if (!column || !dbRowColumnWritable(editor, column)) return;
  const field = editor.fields[column.name];
  if (input.dataset.rowField === 'include') field.include = input.checked;
  else if (input.dataset.rowField === 'null') field.isNull = input.checked;
  else field.value = input.value;
  dbUpdateRowControls(context);
}
function dbUpdateRowControls(context) {
  const editor = context.rowEditor; if (!dbContextCurrent(context) || !editor || !document.getElementById('dbRowFields')) return;
  document.getElementById('dbRowFields').disabled = editor.busy || !dbCanWriteData();
  editor.columns.forEach((column, index) => {
    const field = editor.fields[column.name], value = document.querySelector('#dbRowEditor [data-row-col="' + index + '"][data-row-field="value"]'), nullBox = document.querySelector('#dbRowEditor [data-row-col="' + index + '"][data-row-field="null"]');
    if (value) value.disabled = !field.include || field.isNull; if (nullBox) nullBox.disabled = !field.include || !column.nullable;
  });
  document.getElementById('dbSaveRowBtn').disabled = editor.busy || editor.needsRead || !dbCanWriteData();
  document.getElementById('dbReloadRowBtn').disabled = editor.busy;
  document.getElementById('dbRowMessage').textContent = editor.message || '';
}
function dbCloseRowEditor() { if (!dbContext || dbContext.rowEditor && dbContext.rowEditor.busy) return; if (dbContext.sql) dbContext.sqlDrafts.delete(dbContext.sql.table); dbContext.rowEditor = null; document.getElementById('dbRowEditor').innerHTML = ''; }
function dbRowIdentity(editor) { return editor.primary_key.map(name => name + '=' + (editor.original[name] === null ? 'NULL' : editor.original[name])).join(', '); }

function dbConsumeSQLToken(context, token) {
  if (!token || !context.sql) return;
  context.sql.rows.forEach(row => { if (row.row_token === token) { row.row_token = ''; row.read_only_reason = '凭据已使用，请重新读取'; } });
  if (context.rowEditor && context.rowEditor.token === token) { context.rowEditor.token = ''; context.rowEditor.needsRead = true; }
  dbRenderSQLRows(context); if (context.rowEditor) dbUpdateRowControls(context);
}

async function dbSaveSQLRow() {
  const context = dbContext, editor = context && context.rowEditor;
  if (!dbRequireContext(context, true) || !editor || editor.busy || editor.needsRead || context.sql.table !== editor.table) return;
  const values = Object.create(null);
  editor.columns.forEach(column => { const field = editor.fields[column.name]; if (dbRowColumnWritable(editor, column) && field.include) values[column.name] = field.isNull ? null : field.value; });
  if (editor.mode === 'update' && (!editor.token || !Object.keys(values).length)) { editor.message = '请勾选要修改的字段，必要时重新读取记录。'; dbUpdateRowControls(context); return; }
  if (editor.mode === 'update' && !confirm(`修改 ${context.target.label} 的表 ${editor.table} 中这条记录？\n主键：${dbRowIdentity(editor)}\n修改列：${Object.keys(values).join('、')}`)) return;
  const body = { op: editor.mode, table: editor.table, values }; if (editor.mode === 'update') body.row_token = editor.token;
  if (editor.mode === 'update') dbConsumeSQLToken(context, editor.token);
  editor.busy = true; editor.message = '正在保存…'; editor.token = ''; dbUpdateRowControls(context);
  try {
    const result = await dbDataWrite(context, body);
    if (!dbContextCurrent(context) || context.rowEditor !== editor) return;
    if (context.sql) dbInvalidateSQLCount(context.sql);
    editor.busy = false; dbCloseRowEditor(); toast('保存成功' + (result && result.affected !== undefined ? '，影响 ' + result.affected + ' 行' : '')); await dbReloadSQLRows();
  } catch (e) { editor.needsRead = true; editor.message = '保存失败：' + e.message + '\n草稿已保留，请重新读取记录并核对后再保存。'; }
  finally { editor.busy = false; if (dbContextCurrent(context) && context.rowEditor === editor) dbUpdateRowControls(context); }
}

async function dbReloadSQLDraft() {
  const context = dbContext, editor = context && context.rowEditor;
  if (!dbRequireContext(context) || !editor || editor.busy) return;
  editor.busy = true; editor.message = '正在重新读取，保留填写内容…'; dbUpdateRowControls(context);
  try {
    if (editor.mode === 'insert') { if (!(await dbReloadSQLRows())) throw new Error('未能刷新数据列表，请稍后重试'); editor.needsRead = false; editor.message = '列表已刷新，请先确认没有重复创建，再保存草稿。'; }
    else {
      const first = editor.primary_key[0]; if (!first) throw new Error('没有可靠主键，不能重新绑定记录');
      const original = editor.original[first];
      const data = await dbDataRead(context, { op: 'rows', table: editor.table, limit: 100, offset: 0, filter_column: first, filter_op: original === null ? 'is_null' : 'eq', filter_value: original === null ? '' : original });
      if (!dbContextCurrent(context) || context.rowEditor !== editor) return;
      const row = (data.rows || []).find(item => editor.primary_key.every(key => item.values[key] === editor.original[key]));
      if (!row || !row.row_token || row.read_only_reason || row.truncated) throw new Error('未返回可安全修改的原记录，请刷新列表后重新选择');
      editor.original = { ...row.values }; editor.token = row.row_token; editor.needsRead = false;
      if (context.sql && context.sql.table === editor.table) {
        const shown = context.sql.rows.find(item => editor.primary_key.every(key => item.values[key] === row.values[key]));
        if (shown) Object.assign(shown, { read_only_reason: '', truncated: false }, row);
        dbRenderSQLRows(context);
      }
      editor.message = '已重新读取当前记录，填写草稿保留。请核对当前数据库值：\n' + JSON.stringify(row.values, null, 2);
    }
  } catch (e) { editor.needsRead = true; editor.message = '重新读取失败：' + e.message; }
  finally { editor.busy = false; if (dbContextCurrent(context) && context.rowEditor === editor) dbUpdateRowControls(context); }
}

async function dbDeleteSQLRow(index) {
  const context = dbContext, sql = context && context.sql, row = sql && sql.rows[index];
  if (!dbRequireContext(context, true) || context.rowEditor && context.rowEditor.busy || !row || !row.row_token || row.read_only_reason || row.truncated || sql.read_only_reason || !(sql.primary_key || []).length) return;
  const identity = { primary_key: sql.primary_key || [], original: row.values };
  if (!confirm(`删除 ${context.target.label} 的表 ${sql.table} 中这条记录？\n主键：${dbRowIdentity(identity)}\n只删除这一行，操作不可恢复。`)) return;
  const token = row.row_token; dbConsumeSQLToken(context, token);
  try {
    await dbDataWrite(context, { op: 'delete', table: sql.table, row_token: token });
    if (dbContextCurrent(context) && context.sql === sql) { dbInvalidateSQLCount(sql); toast('记录已删除'); await dbReloadSQLRows(); }
  } catch (e) { if (dbContextCurrent(context) && context.sql === sql) document.getElementById('dbSQLMessage').textContent = '删除失败：' + e.message + '；请重新读取列表后重试。'; }
}

function dbInitRedis(context) {
  document.getElementById('dbDataPane').innerHTML = `<div class="responsive-toolbar"><label style="flex:1;min-width:0">键匹配（SCAN）<input id="dbRedisPattern" value="*" oninput="dbRedisPatternInput(this)" style="display:block;width:100%;padding:6px"></label><button onclick="dbScanRedis(true)">搜索键</button>${dbCanWriteData() ? '<button onclick="dbNewRedisKey()">新增键</button>' : ''}</div>
    <div class="responsive-toolbar" style="margin-top:8px"><input id="dbRedisLookup" placeholder="精确键名（允许空键及空格）" style="flex:1;min-width:0;padding:6px"><button onclick="dbGetRedisKey(document.getElementById('dbRedisLookup').value)">查看键</button></div>
    <div id="dbRedisMessage" class="d-note" role="status"></div><div id="dbRedisKeys"></div><div id="dbRedisEditor"></div>`;
  dbScanRedis(true);
}

const REDIS_TREE_SEPS = [':', '/', '.', '-', '_'];
const REDIS_TREE_APPEND_MAX = 5000;

function dbRedisPatternInput(input) {
  const state = dbContext && dbContext.redis;
  if (!state || !input) return;
  state.rawPattern = null;
  state.rawPatternInput = '';
}

function dbEscapeRedisGlob(text) {
  return String(text).replace(/[*?[\]\\]/g, '\\$&');
}

function dbRedisNeedsQuotedLabel(text) {
  return /[\x00-\x1f\x7f]/.test(text) || /^\s|\s$/.test(text);
}

function dbRedisSegmentHtml(segment, kind, fullKey) {
  if (segment === '') {
    if (kind === 'folder') return '<em>空前缀 ""</em>';
    return fullKey === '' ? '<em>空键 ""</em>' : '<em>空末段 ""</em>';
  }
  return esc(dbRedisNeedsQuotedLabel(segment) ? JSON.stringify(segment) : segment);
}

function dbBuildRedisTree(keys, sep) {
  const root = { folders: new Map(), leaves: [] };
  (Array.isArray(keys) ? keys : []).forEach((item, index) => {
    if (!item || typeof item.key !== 'string') return;
    const key = item.key;
    if (sep && key.includes(sep)) {
      const parts = key.split(sep);
      let node = root, prefix = '';
      for (let i = 0; i < parts.length - 1; i++) {
        const segment = parts[i];
        prefix = i === 0 ? segment : prefix + sep + segment;
        let folder = node.folders.get(segment);
        if (!folder) {
          folder = { segment, prefix, folders: new Map(), leaves: [], count: 0 };
          node.folders.set(segment, folder);
        }
        folder.count++;
        node = folder;
      }
      node.leaves.push({ index, item, leafName: parts[parts.length - 1] });
    } else {
      root.leaves.push({ index, item, leafName: key });
    }
  });
  return root;
}

function dbRenderRedisTreeNodes(node, depth, context) {
  const state = context.redis, writable = dbCanWriteData();
  const activeKey = context.redisEditor && !context.redisEditor.isNew ? context.redisEditor.key : null;
  const folders = [...node.folders.values()].sort((a, b) => a.segment < b.segment ? -1 : a.segment > b.segment ? 1 : 0);
  const leaves = node.leaves.slice().sort((a, b) => a.leafName < b.leafName ? -1 : a.leafName > b.leafName ? 1 : a.index - b.index);
  const indentDepth = Math.min(depth, 6);
  let html = '';
  for (const folder of folders) {
    const folderId = state.treeFolders.push(folder.prefix) - 1;
    const expanded = state.expanded.has(folder.prefix);
    const folderTitle = JSON.stringify(folder.prefix + state.sep) + '（' + folder.count + ' 个键）';
    html += `<div class="redis-tree-item" role="treeitem" aria-expanded="${expanded}"><div class="redis-tree-row redis-tree-folder" style="--depth:${indentDepth}"><button type="button" class="redis-tree-name" data-redis-folder="${folderId}" aria-expanded="${expanded}" title="${esc(folderTitle)}" onclick="dbToggleRedisFolder(Number(this.dataset.redisFolder))"><span class="redis-tree-caret" aria-hidden="true">${expanded ? '▾' : '▸'}</span><span class="redis-tree-icon" aria-hidden="true">📁</span><span class="redis-tree-label">${dbRedisSegmentHtml(folder.segment, 'folder', folder.prefix)}</span></button><small class="redis-tree-meta">${folder.count}</small><button type="button" class="redis-tree-act" data-redis-folder="${folderId}" title="按此前缀匹配扫描" onclick="dbScanRedisPrefix(Number(this.dataset.redisFolder))">扫描</button>${writable ? `<button type="button" class="redis-tree-act redis-tree-add" data-role-action="database.manage" data-redis-folder="${folderId}" title="在此前缀下新建键" onclick="dbNewRedisKey(dbRedisFolderNewKey(Number(this.dataset.redisFolder)))">+ 新建</button>` : ''}</div>${expanded ? `<div class="redis-tree-group" role="group">${dbRenderRedisTreeNodes(folder, depth + 1, context)}</div>` : ''}</div>`;
  }
  for (const leaf of leaves) {
    const item = leaf.item;
    const isActive = activeKey !== null && activeKey === item.key;
    const keyType = state.keyTypes.get(item.key) || item.type || '';
    html += `<div class="redis-tree-item" role="treeitem"><div class="redis-tree-row${isActive ? ' active' : ''}" style="--depth:${indentDepth}"><button type="button" class="redis-tree-name redis-tree-leaf" data-db-key-index="${leaf.index}" title="${esc(JSON.stringify(item.key))}" onclick="dbOpenScannedKey(Number(this.dataset.dbKeyIndex))"><span class="redis-tree-caret" aria-hidden="true"></span><span class="redis-tree-label">${dbRedisSegmentHtml(leaf.leafName, 'leaf', item.key)}</span>${keyType ? `<span class="redis-tree-type">${esc(keyType)}</span>` : ''}<span class="redis-tree-open">查看</span></button></div></div>`;
  }
  return html;
}

function dbRenderRedisKeys(context = dbContext) {
  if (!dbContextCurrent(context) || context.target.type !== 'redis') return;
  const state = context.redis, box = document.getElementById('dbRedisKeys');
  if (!box || !state || !state.loaded) return;
  const prevScroll = box.querySelector('.redis-tree, .table-scroll');
  const scrollTop = prevScroll ? prevScroll.scrollTop : 0;
  const isTree = state.view !== 'list';
  state.treeFolders = [];
  let bodyHtml = '', hasFolders = false;
  if (isTree) {
    const tree = dbBuildRedisTree(state.keys, state.sep);
    hasFolders = tree.folders.size > 0;
    bodyHtml = `<div class="redis-tree" role="tree" aria-label="Redis 键目录树">${state.keys.length ? dbRenderRedisTreeNodes(tree, 0, context) : '<div class="redis-tree-empty">本次扫描没有匹配的键</div>'}</div>`;
  } else {
    const activeKey = context.redisEditor && !context.redisEditor.isNew ? context.redisEditor.key : null;
    bodyHtml = `<div class="table-scroll"><table><thead><tr><th>键</th><th>类型</th><th></th></tr></thead><tbody>${state.keys.map((item, index) => {
      const isActive = activeKey !== null && activeKey === item.key;
      const keyType = state.keyTypes.get(item.key) || item.type || '';
      return `<tr${isActive ? ' class="redis-list-active"' : ''}><td style="max-width:300px;overflow-wrap:anywhere;white-space:normal">${item.key === '' ? '<em>空键 ""</em>' : esc(JSON.stringify(item.key))}</td><td>${esc(keyType)}</td><td><button type="button" data-db-key-index="${index}" onclick="dbOpenScannedKey(Number(this.dataset.dbKeyIndex))">查看</button></td></tr>`;
    }).join('') || '<tr><td colspan="3">本次扫描没有匹配的键</td></tr>'}</tbody></table></div>`;
  }
  const toolbarHtml = `<div class="responsive-toolbar redis-view-bar"><div class="seg" role="group" aria-label="键视图"><button id="dbRedisViewTree" type="button" aria-pressed="${isTree}" onclick="dbSetRedisView('tree')">树形</button><button id="dbRedisViewList" type="button" aria-pressed="${!isTree}" onclick="dbSetRedisView('list')">列表</button></div>${isTree ? `<label class="redis-sep-label">分隔符 <select id="dbRedisSep" onchange="dbSetRedisSep(this.value)">${REDIS_TREE_SEPS.map(sep => `<option value="${esc(sep)}"${state.sep === sep ? ' selected' : ''}>${esc(sep === ':' ? ':（默认）' : sep)}</option>`).join('')}</select></label><button id="dbRedisExpandAll" type="button" onclick="dbExpandAllRedis(true)" ${hasFolders ? '' : 'disabled'}>展开全部</button><button id="dbRedisCollapseAll" type="button" onclick="dbExpandAllRedis(false)" ${hasFolders ? '' : 'disabled'}>收起全部</button>` : ''}</div>`;
  const canAppend = !state.appendCapped && state.next !== '0' && state.keys.length > 0 && state.keys.length < REDIS_TREE_APPEND_MAX;
  const pagerHtml = `<div class="responsive-toolbar" style="margin:8px 0"><button type="button" onclick="dbRedisPage(-1)" ${state.history.length ? '' : 'disabled'}>上一页</button><button id="dbRedisNext" type="button" onclick="dbRedisPage(1)" ${state.next !== '0' ? '' : 'disabled'}>继续扫描</button><button id="dbRedisAppend" type="button" onclick="dbAppendScanRedis()" title="继续扫描并将新键去重合并到当前视图（最多 ${REDIS_TREE_APPEND_MAX} 个）" ${canAppend ? '' : 'disabled'}>追加扫描</button><span class="d-note" style="margin:0">${state.next === '0' ? '本轮扫描结束' : '还有扫描游标；空页也可继续'}。键在扫描期间可能变化或重复。</span></div>`;
  box.innerHTML = toolbarHtml + bodyHtml + pagerHtml;
  const nextScroll = box.querySelector('.redis-tree, .table-scroll');
  if (nextScroll && scrollTop) nextScroll.scrollTop = scrollTop;
}

function dbSetRedisView(view) {
  const context = dbContext;
  if (!dbRequireContext(context)) return;
  context.redis.view = view === 'list' ? 'list' : 'tree';
  dbRenderRedisKeys(context);
}

function dbSetRedisSep(sep) {
  const context = dbContext;
  if (!dbRequireContext(context) || !REDIS_TREE_SEPS.includes(sep)) return;
  context.redis.sep = sep;
  dbRenderRedisKeys(context);
}

function dbToggleRedisFolder(folderId) {
  const context = dbContext;
  if (!dbRequireContext(context)) return;
  const state = context.redis;
  if (!Number.isInteger(folderId) || folderId < 0 || folderId >= state.treeFolders.length) return;
  const prefix = state.treeFolders[folderId];
  if (state.expanded.has(prefix)) state.expanded.delete(prefix);
  else state.expanded.add(prefix);
  dbRenderRedisKeys(context);
}

function dbExpandAllRedis(expand) {
  const context = dbContext;
  if (!dbRequireContext(context)) return;
  const state = context.redis;
  if (!expand) state.expanded.clear();
  else {
    const walk = node => node.folders.forEach(folder => { state.expanded.add(folder.prefix); walk(folder); });
    walk(dbBuildRedisTree(state.keys, state.sep));
  }
  dbRenderRedisKeys(context);
}

function dbRedisFolderNewKey(folderId) {
  const state = dbContext && dbContext.redis;
  if (!state || !Number.isInteger(folderId) || folderId < 0 || folderId >= state.treeFolders.length) return '';
  return state.treeFolders[folderId] + state.sep;
}

function dbScanRedisPrefix(folderId) {
  const context = dbContext;
  if (!dbRequireContext(context) || dbWriteBusy.has(context.target.key) || context.redis.scanBusy) return;
  const state = context.redis;
  if (!Number.isInteger(folderId) || folderId < 0 || folderId >= state.treeFolders.length) return;
  const prefix = state.treeFolders[folderId];
  const pattern = dbEscapeRedisGlob(prefix + state.sep) + '*';
  const input = document.getElementById('dbRedisPattern');
  if (input) {
    input.value = pattern;
    state.rawPattern = pattern;
    state.rawPatternInput = input.value;
  }
  state.expanded.add(prefix);
  return dbScanRedis(true, undefined, false, pattern);
}

function dbAppendScanRedis() {
  const context = dbContext;
  if (!dbRequireContext(context) || dbWriteBusy.has(context.target.key) || context.redis.scanBusy) return;
  return dbScanRedis(false, undefined, true);
}

async function dbScanRedis(reset, cursor, append = false, exactPattern = undefined) {
  const context = dbContext;
  if (!dbRequireContext(context) || dbWriteBusy.has(context.target.key) || context.redis.scanBusy) return;
  const state = context.redis;
  if (append) {
    if (state.appendCapped || state.next === '0' || !state.keys.length || state.keys.length >= REDIS_TREE_APPEND_MAX) return;
    cursor = state.next;
  } else {
    if (reset) {
      if (typeof exactPattern === 'string') {
        state.pattern = exactPattern;
      } else {
        const inputVal = document.getElementById('dbRedisPattern').value;
        if (state.rawPattern !== null && inputVal === state.rawPatternInput) state.pattern = state.rawPattern;
        else { state.pattern = inputVal; state.rawPattern = null; state.rawPatternInput = ''; }
      }
      state.history = [];
      cursor = '0';
    }
    if (cursor === undefined) cursor = state.cursor || '0';
  }
  const batchCursor = String(cursor);
  const ticket = state.scanTicket = (state.scanTicket || 0) + 1;
  state.scanBusy = true;
  document.getElementById('dbRedisMessage').textContent = '正在扫描键…';
  try {
    const result = await dbDataRead(context, { op: 'scan', pattern: state.pattern, cursor: batchCursor, limit: 100 });
    if (!dbContextCurrent(context) || state.scanTicket !== ticket) return;
    const incoming = Array.isArray(result.keys) ? result.keys : [];
    incoming.forEach(item => { if (item && typeof item.key === 'string' && item.type) state.keyTypes.set(item.key, item.type); });
    state.loaded = true;
    const nextCursor = String(result.cursor || '0');
    const skippedNote = result.skipped_binary_or_large_keys ? '；跳过 ' + result.skipped_binary_or_large_keys + ' 个无法安全表示或过大的键。' : '';
    if (append) {
      const seen = new Set(state.keys.map(item => item.key));
      let added = 0, partialTruncated = false;
      for (const item of incoming) {
        if (!item || typeof item.key !== 'string' || seen.has(item.key)) continue;
        if (state.keys.length >= REDIS_TREE_APPEND_MAX) { partialTruncated = true; break; }
        seen.add(item.key);
        state.keys.push(item);
        added++;
      }
      state.appended = true;
      if (partialTruncated) {
        state.next = batchCursor;
        state.appendCapped = true;
        dbRenderRedisKeys(context);
        document.getElementById('dbRedisMessage').textContent = '追加 ' + added + ' 个键，已达单树合并上限 ' + REDIS_TREE_APPEND_MAX + ' 个键（本批剩余键未并入），可点击“继续扫描”翻页查看或缩小匹配范围' + skippedNote;
      } else {
        state.next = nextCursor;
        state.appendCapped = state.keys.length >= REDIS_TREE_APPEND_MAX;
        dbRenderRedisKeys(context);
        document.getElementById('dbRedisMessage').textContent = '追加 ' + added + ' 个键，当前共 ' + state.keys.length + ' 个键' + (state.appendCapped && state.next !== '0' ? '（已达单树合并上限 ' + REDIS_TREE_APPEND_MAX + ' 个键，可点击“继续扫描”翻页查看或缩小匹配范围）' : '') + skippedNote;
      }
    } else {
      state.appended = false;
      state.appendCapped = false;
      state.keys = incoming;
      state.cursor = batchCursor;
      state.next = nextCursor;
      dbRenderRedisKeys(context);
      document.getElementById('dbRedisMessage').textContent = '本次返回 ' + state.keys.length + ' 个键' + skippedNote;
    }
  } catch (e) { if (dbContextCurrent(context) && state.scanTicket === ticket) document.getElementById('dbRedisMessage').textContent = '扫描失败：' + e.message; }
  finally { if (state.scanTicket === ticket) state.scanBusy = false; }
}
function dbRedisPage(direction) {
  const context = dbContext; if (!dbRequireContext(context) || dbWriteBusy.has(context.target.key) || context.redis.scanBusy) return;
  const state = context.redis;
  if (direction > 0 && state.next !== '0') { state.history.push(state.cursor); dbScanRedis(false, state.next); }
  else if (direction < 0 && state.history.length) dbScanRedis(false, state.history.pop());
}
function dbOpenScannedKey(index) { const item = dbContext && dbContext.redis.keys[index]; if (item) dbGetRedisKey(item.key); }

function dbRedisEntries(type, entries) {
  return (Array.isArray(entries) ? entries : []).map(entry => type === 'hash' ? { field: entry.field === undefined ? '' : entry.field, value: entry.value }
    : type === 'zset' ? { value: entry.value, score: entry.score } : { value: entry.value });
}

async function dbGetRedisKey(key, preserveDraft = false, reveal = true) {
  const context = dbContext;
  if (!dbRequireContext(context) || dbWriteBusy.has(context.target.key)) return;
  const ticket = context.redis.getTicket = (context.redis.getTicket || 0) + 1, previous = context.redisEditor;
  document.getElementById('dbRedisMessage').textContent = '正在读取键 ' + JSON.stringify(key) + '…';
  try {
    const data = await dbDataRead(context, { op: 'get', key });
    if (!dbContextCurrent(context) || context.redis.getTicket !== ticket) return;
    if (data.exists && data.key_type) context.redis.keyTypes.set(key, data.key_type);
    else {
      context.redis.keyTypes.delete(key);
      context.redis.keys.forEach(item => { if (item && item.key === key) delete item.type; });
    }
    const readonly = data.exists && (data.read_only || data.truncated || !data.row_token || !['string', 'hash', 'list', 'set', 'zset'].includes(data.key_type));
    if (preserveDraft && previous && previous.key === key) {
      previous.token = data.row_token || ''; previous.original = data; previous.isNew = !data.exists;
      if (!data.exists && previous.ttlMode === 'keep') previous.ttlMode = 'persist';
      previous.needsRead = !!readonly; previous.readOnly = !!readonly;
      previous.message = readonly ? '当前键不能安全修改；已保留草稿。' : !data.exists ? '键已不存在，草稿保留；保存会新建此键。' : '键已重新读取，草稿保留。当前数据库值：\n' + JSON.stringify(data.key_type === 'string' ? data.value : dbRedisEntries(data.key_type, data.entries), null, 2);
      if (data.exists && data.key_type !== previous.keyType) { previous.needsRead = true; previous.message = '键的类型已变化，请重新打开该键；当前草稿仍保留。'; }
      dbRenderRedisEditor(context);
    } else {
      context.redisEditor = { isNew: !data.exists, key, keyPrefix: '', keySuffix: '', keyType: data.exists ? data.key_type : 'string', value: data.value == null ? '' : String(data.value), entries: JSON.stringify(dbRedisEntries(data.key_type, data.entries), null, 2), token: data.row_token || '', original: data, ttlMode: data.exists ? 'keep' : 'persist', ttlValue: '', busy: false, needsRead: !!readonly, readOnly: !!readonly, message: readonly ? (data.warning || data.note || data.read_only_reason || (data.truncated ? '内容已截断，仅可查看，不能安全修改。' : '该类型或内容暂不支持安全修改。')) : data.exists ? '' : '键不存在，可以新建；若其它客户端抢先创建，保存将被拒绝。' };
      dbRenderRedisEditor(context);
    }
    dbRenderRedisKeys(context);
    dbRenderIdentity(context);
    document.getElementById('dbRedisMessage').textContent = '';
    if (reveal && !preserveDraft) dbRevealEditor('dbRedisEditor', data.exists ? '#dbRedisEditValue' : '#dbRedisEditKey');
  } catch (e) { if (dbContextCurrent(context) && context.redis.getTicket === ticket) document.getElementById('dbRedisMessage').textContent = '读取失败：' + e.message; }
}

function dbNewRedisKey(initialKey = '') {
  const context = dbContext; if (!dbRequireContext(context, true)) return;
  const raw = typeof initialKey === 'string' ? initialKey : '';
  const lockPrefix = /[\r\n\u0000]/.test(raw);
  context.redis.getTicket = (context.redis.getTicket || 0) + 1;
  context.redisEditor = { isNew: true, key: raw, keyPrefix: lockPrefix ? raw : '', keySuffix: '', keyType: 'string', value: '', entries: '', token: '', original: { exists: false }, ttlMode: 'persist', ttlValue: '', busy: false, needsRead: false, readOnly: false, message: '仅创建不存在的键，不会覆盖同名现有键。空键和空字符串值均有效。' };
  dbRenderRedisKeys(context);
  dbRenderIdentity(context);
  dbRenderRedisEditor(context);
  dbRevealEditor('dbRedisEditor', '#dbRedisEditKey');
  const input = document.getElementById('dbRedisEditKey');
  if (input && input.value) input.setSelectionRange(input.value.length, input.value.length);
}

function dbClearRedisKeyPrefix() {
  const context = dbContext, editor = context && context.redisEditor;
  if (!dbRequireContext(context, true) || !editor || !editor.isNew || editor.busy) return;
  const suffix = document.getElementById('dbRedisEditKey') ? document.getElementById('dbRedisEditKey').value : (editor.keySuffix || '');
  editor.keyPrefix = '';
  editor.keySuffix = '';
  editor.key = suffix;
  dbRenderIdentity(context);
  dbRenderRedisEditor(context);
  dbRevealEditor('dbRedisEditor', '#dbRedisEditKey');
}

function dbRenderRedisEditor(context) {
  const editor = context.redisEditor; if (!editor || !dbContextCurrent(context)) return;
  const readOnly = editor.readOnly || !dbCanWriteData();
  const hasLockedPrefix = !!(editor.isNew && editor.keyPrefix);
  document.getElementById('dbRedisEditor').innerHTML = `<div class="card" style="margin-top:12px"><h3>${editor.isNew ? '新增 Redis 键' : 'Redis 键值'}</h3><div class="d-note">当前类型：${esc(editor.original.key_type || '新建')} · TTL：${editor.original.exists ? editor.original.ttl === -1 ? '永久' : editor.original.ttl + ' 秒' : '键不存在'}${editor.original.size !== undefined ? ' · 大小/成员数：' + esc(editor.original.size) : ''}</div>
    ${editor.original.binary ? '<details><summary>二进制值（Base64，只读）</summary><pre style="white-space:pre-wrap;overflow-wrap:anywhere">' + esc(JSON.stringify(editor.original.base64_values || [], null, 2)) + '</pre></details>' : ''}
    <div id="dbRedisFullKey" class="d-note" style="overflow-wrap:anywhere">完整键名：${esc(JSON.stringify(editor.key))}</div>
    <fieldset id="dbRedisFields" style="border:0">${hasLockedPrefix ? `<div id="dbRedisLockedPrefix" class="d-note" style="display:flex;flex-wrap:wrap;align-items:center;gap:6px;margin:0 0 6px"><span style="min-width:0;overflow-wrap:anywhere">已锁定前缀：<code>${esc(JSON.stringify(editor.keyPrefix))}</code></span><button id="dbRedisClearPrefixBtn" type="button" data-role-action="database.manage" onclick="dbClearRedisKeyPrefix()">取消前缀</button></div>` : ''}<div class="form-grid" style="max-width:none"><div><label>${hasLockedPrefix ? '子键后缀（拼接到锁定前缀后，可为空）' : '键名（原样保留空格，可为空）'}</label><input id="dbRedisEditKey" oninput="dbRedisFieldChanged(this)" ${editor.isNew ? '' : 'readonly'}></div><div><label>类型</label><select id="dbRedisEditType" onchange="dbRedisTypeChanged()" style="width:100%" ${editor.isNew ? '' : 'disabled'}>${['string', 'hash', 'list', 'set', 'zset'].map(type => `<option value="${type}">${type}</option>`).join('')}</select></div></div>
    <label style="display:block;margin:8px 0">${editor.keyType === 'string' ? '字符串值（可为空）' : '集合内容：JSON 数组；保存将替换整个键值，不是追加。'}</label><textarea id="dbRedisEditValue" rows="6" oninput="dbRedisFieldChanged(this)" style="width:100%;font-family:ui-monospace,monospace" ${readOnly ? 'readonly' : ''}></textarea>
    ${editor.keyType === 'string' ? '' : `<div class="d-note">${editor.keyType === 'hash' ? '示例 [{"field":"name","value":"Alice"}]' : editor.keyType === 'zset' ? '示例 [{"value":"member","score":"1.5"}]' : '示例 [{"value":"item"}]'}；所有值与分数均用字符串，集合至少包含一个条目。</div>`}
    <div class="responsive-toolbar" style="margin:8px 0"><label>有效期 <select id="dbRedisTTLMode" onchange="dbRedisFieldChanged()">${editor.isNew ? '' : '<option value="keep">保留剩余 TTL</option>'}<option value="persist">永久</option><option value="seconds">设置秒数</option></select></label><input id="dbRedisTTLValue" inputmode="numeric" placeholder="正整数秒" oninput="dbRedisFieldChanged()" style="width:130px;max-width:100%"></div></fieldset>
    <div class="responsive-toolbar">${dbCanWriteData() ? `<button id="dbRedisSaveBtn" class="primary" onclick="dbSaveRedis()">${editor.isNew ? '创建键' : '保存完整键值'}</button>${editor.isNew ? '' : '<button id="dbRedisExpireBtn" onclick="dbExpireRedis()">仅修改有效期</button><button id="dbRedisDeleteBtn" class="danger" onclick="dbDeleteRedis()">删除此键</button>'}` : ''}<button id="dbRedisReloadBtn" onclick="dbReloadRedisDraft()">重新读取键</button></div><div id="dbRedisEditorMessage" class="d-note" role="status" style="white-space:pre-wrap;margin-top:8px"></div></div>`;
  document.getElementById('dbRedisEditKey').value = hasLockedPrefix ? (editor.keySuffix || '') : editor.key; editor.keyInputValue = document.getElementById('dbRedisEditKey').value; document.getElementById('dbRedisEditType').value = editor.keyType;
  document.getElementById('dbRedisEditValue').value = editor.keyType === 'string' ? editor.value : editor.entries;
  editor.valueInputValue = document.getElementById('dbRedisEditValue').value;
  document.getElementById('dbRedisTTLMode').value = editor.ttlMode; document.getElementById('dbRedisTTLValue').value = editor.ttlValue;
  dbUpdateRedisControls(context);
}
function dbRedisFieldChanged(input) {
  const context = dbContext, editor = context && context.redisEditor; if (!editor || editor.busy) return;
  if (editor.isNew) {
    const value = document.getElementById('dbRedisEditKey').value;
    if (input && input.id === 'dbRedisEditKey' || value !== editor.keyInputValue) {
      editor.keyInputValue = value;
      if (editor.keyPrefix) { editor.keySuffix = value; editor.key = editor.keyPrefix + value; }
      else editor.key = value;
      document.getElementById('dbRedisFullKey').textContent = '完整键名：' + JSON.stringify(editor.key);
    }
  }
  const value = document.getElementById('dbRedisEditValue').value;
  if (input && input.id === 'dbRedisEditValue' || value !== editor.valueInputValue) {
    if (editor.keyType === 'string') editor.value = value; else editor.entries = value;
    editor.valueInputValue = value;
  }
  editor.ttlMode = document.getElementById('dbRedisTTLMode').value; editor.ttlValue = document.getElementById('dbRedisTTLValue').value;
  dbUpdateRedisControls(context);
}
function dbRedisTypeChanged() {
  const context = dbContext, editor = context && context.redisEditor; if (!editor || !editor.isNew || editor.busy) return;
  const type = document.getElementById('dbRedisEditType').value; dbRedisFieldChanged(); editor.keyType = type;
  if (!editor.entries) editor.entries = JSON.stringify(type === 'hash' ? [{ field: 'field', value: '' }] : type === 'zset' ? [{ value: 'member', score: '0' }] : [{ value: '' }], null, 2);
  dbRenderRedisEditor(context);
}
function dbUpdateRedisControls(context) {
  const editor = context.redisEditor; if (!dbContextCurrent(context) || !editor || !document.getElementById('dbRedisFields')) return;
  document.getElementById('dbRedisFields').disabled = editor.busy || !dbCanWriteData() || editor.readOnly;
  document.getElementById('dbRedisTTLValue').disabled = editor.ttlMode !== 'seconds';
  ['dbRedisSaveBtn', 'dbRedisExpireBtn', 'dbRedisDeleteBtn'].forEach(id => { const button = document.getElementById(id); if (button) button.disabled = editor.busy || editor.needsRead || editor.readOnly || !dbCanWriteData() || (id === 'dbRedisExpireBtn' && editor.ttlMode === 'keep'); });
  document.getElementById('dbRedisReloadBtn').disabled = editor.busy;
  document.getElementById('dbRedisEditorMessage').textContent = editor.message || '';
}
function dbRedisTTL(editor) {
  if (editor.ttlMode === 'keep') return undefined;
  if (editor.ttlMode === 'persist') return -1;
  if (!/^[1-9]\d*$/.test(editor.ttlValue) || !Number.isSafeInteger(Number(editor.ttlValue))) throw new Error('有效期请输入正整数秒，0 不表示永久；永久请选“永久”。');
  return Number(editor.ttlValue);
}
function dbReloadRedisDraft() {
  const context = dbContext; if (!context || !context.redisEditor || context.redisEditor.busy) return;
  return dbGetRedisKey(context.redisEditor.key, true);
}

async function dbRedisWrite(op) {
  const context = dbContext, editor = context && context.redisEditor;
  if (!dbRequireContext(context, true) || !editor || editor.busy || editor.needsRead || editor.readOnly) return;
  dbRedisFieldChanged();
  const body = { op, key: editor.key };
  try {
    if (!editor.isNew) { if (!editor.token) throw new Error('请先重新读取当前键'); body.row_token = editor.token; }
    if (op === 'set') {
      body.key_type = editor.keyType;
      if (editor.keyType === 'string') body.value = editor.value;
      else {
        const entries = JSON.parse(editor.entries);
        if (!Array.isArray(entries) || !entries.length || !entries.every(entry => entry && typeof entry === 'object' && typeof entry.value === 'string' && (editor.keyType !== 'hash' || typeof entry.field === 'string') && (editor.keyType !== 'zset' || typeof entry.score === 'string'))) throw new Error('集合应为非空 JSON 数组；value/field/score 按示例使用字符串。');
        body.entries = entries.map(entry => editor.keyType === 'hash' ? { field: entry.field, value: entry.value } : editor.keyType === 'zset' ? { value: entry.value, score: entry.score } : { value: entry.value });
      }
      const ttl = dbRedisTTL(editor); if (ttl !== undefined) body.ttl = ttl;
    } else if (op === 'expire') { const ttl = dbRedisTTL(editor); if (ttl === undefined) throw new Error('请选择新的有效期或永久'); body.ttl = ttl; }
    if (op !== 'set' && editor.isNew) throw new Error('请先读取已存在的键');
  } catch (e) { editor.message = '输入有误：' + e.message; dbUpdateRedisControls(context); return; }
  const description = op === 'delete' ? '删除此键（不可恢复）' : op === 'expire' ? '修改有效期为 ' + (body.ttl === -1 ? '永久' : body.ttl + ' 秒') : '完整替换当前键值，集合条目不会合并';
  if (!editor.isNew && !confirm(`${context.target.label}\n键：${JSON.stringify(editor.key)}\n确认${description}？`)) return;
  editor.busy = true; editor.token = ''; editor.message = '正在保存…'; dbUpdateRedisControls(context);
  try {
    await dbDataWrite(context, body);
    if (!dbContextCurrent(context) || context.redisEditor !== editor) return;
    const targetKey = body.key, targetType = editor.keyType;
    if (op === 'delete') context.redis.keyTypes.delete(targetKey);
    toast(op === 'delete' ? '键已删除' : 'Redis 数据已保存'); editor.busy = false; editor.needsRead = true; editor.message = '操作成功，正在重新读取键以获取最新内容。';
    await dbGetRedisKey(targetKey, false, false);
    if (!dbContextCurrent(context)) return;
    if (context.redis.appended) {
      const state = context.redis;
      if (op === 'delete') {
        state.keys = state.keys.filter(item => item.key !== targetKey);
        state.keyTypes.delete(targetKey);
        if (state.keys.length < REDIS_TREE_APPEND_MAX) state.appendCapped = false;
      } else if (op === 'set') {
        state.keyTypes.set(targetKey, targetType);
        if (!state.keys.some(item => item.key === targetKey) && state.keys.length < REDIS_TREE_APPEND_MAX) {
          state.keys.push({ key: targetKey, type: targetType });
        }
      }
      dbRenderRedisKeys(context);
    } else {
      await dbScanRedis(false);
    }
  } catch (e) { editor.needsRead = true; editor.message = '操作失败：' + e.message + '\n草稿已保留，请重新读取键后核对再操作。'; }
  finally { editor.busy = false; if (dbContextCurrent(context) && context.redisEditor === editor) dbUpdateRedisControls(context); }
}
function dbSaveRedis() { return dbRedisWrite('set'); }
function dbDeleteRedis() { return dbRedisWrite('delete'); }
function dbExpireRedis() { return dbRedisWrite('expire'); }
