// ---- 查询控制台 ----
function openDBConsole(name, type) {
  const conn = dbFor === selId && dbList.find(item => item.name === name);
  const target = dbTarget(selId, conn || { name, type });
  dbConsoleName = name; dbConsoleType = type;
  const node = nodes.find(item => item.id === selId);
  const context = dbContext = { target, session: ++dbSession, listed: !!conn, capable: !!(node && node.db_data && type !== 'dm'), tab: node && node.db_data && type !== 'dm' ? 'data' : 'console', query: '', rawResult: null, rawResults: [], activeReadQueries: 0, rawTicket: 0, readTicket: 0, sql: null, rowEditor: null, sqlDrafts: new Map(), redis: { cursor: '0', history: [], pattern: '*', keys: [] }, redisEditor: null };
  document.getElementById('dbTitle').textContent = `${dbTypeName(type)} · ${target.label}`;
  const ph = type === 'redis' ? 'redis 命令，如：KEYS *  或  GET foo  或  INFO' : type === 'dm' || type === 'oracle' ? 'SQL，如：SELECT * FROM t FETCH FIRST 50 ROWS ONLY' : type === 'sqlserver' ? 'SQL，如：SELECT TOP 100 * FROM t' : 'SQL，如：SELECT * FROM t LIMIT 100';
  const upgrade = assignedRoleAction('agent.upgrade', canManage()) && node && node.preserve_upgrade ? '<button onclick="upgradeDBAgent()">升级 Agent</button>' : '';
  document.getElementById('dbBody').innerHTML = `<div id="dbContextNotice" class="d-note" role="status"></div><div id="dbIdentityInfo"></div>
    ${context.capable ? `<div class="page-tabs" role="tablist" aria-label="数据库"><button id="dbDataTab" type="button" role="tab" aria-selected="true" onclick="dbSelectTab('data')">可视化数据</button>${dbCanRunConsole(type) ? '<button id="dbConsoleTab" type="button" role="tab" aria-selected="false" onclick="dbSelectTab(\'console\')">SQL / 命令控制台</button>' : ''}</div><div id="dbDataPane"></div>` : `<div class="d-note">${type === 'dm' ? '达梦连接使用 SQL 控制台执行查询和写入；可视化表格管理暂不支持。' : `该 Agent 尚不支持可视化数据管理，请升级 Agent。${upgrade}`}${!dbCanRunConsole(type) ? ' 当前账号不能使用命令控制台。' : ''}</div>`}
    ${dbCanRunConsole(type) ? `<div id="dbConsolePane" ${context.tab === 'data' ? 'hidden' : ''}>
      <div class="responsive-toolbar" style="margin-bottom:6px"><label>快捷模板 <select id="dbQueryTemplate" onchange="dbApplyQueryTemplate(this.value)">${dbQueryTemplates(type).map((template, index) => `<option value="${index}">${esc(template.name)}</option>`).join('')}</select></label></div>
      <textarea id="dbQ" rows="4" placeholder="${esc(type === 'redis' ? '例如 GET example:key；一次执行一条命令' : ph)}" oninput="dbContext.query=this.value" onkeydown="if(event.key==='Enter'&&(event.ctrlKey||event.metaKey)&&!event.isComposing){event.preventDefault();runDBQuery()}" style="display:block;width:100%;min-width:0;padding:8px;font-family:ui-monospace,monospace"></textarea>
      ${type === 'redis' ? '' : '<details id="dbQueryHistory"><summary>最近执行的 SQL</summary><div class="d-note">仅保存在此浏览器，不保存查询结果。</div><div id="dbQueryHistoryList" class="command-history-list"></div></details>'}
      <div class="responsive-toolbar" style="margin-top:8px"><button id="dbQueryRun" class="primary" onclick="runDBQuery()">执行</button>${type === 'redis' ? '' : '<span id="dbReadActive" class="d-note">并行查询 0/64</span>'}<span class="d-note" style="margin:0">${type === 'redis' ? 'Ctrl/⌘+Enter 执行；一次一条命令。' : 'Ctrl/⌘+Enter 执行；只读 SQL 可同时运行最多 64 条；多条 SQL 用分号分隔，同一事务执行，失败全部回滚（最多 200 条）。'}写入或未知命令将确认目标。</span></div><div id="dbResult" style="margin-top:10px"></div></div>` : ''}`;
  renderSQLHistory(context);
  openDrawer('dbDrawer');
  dbRenderIdentity(context);
  if (context.capable) dbInitData(context);
  setTimeout(() => { const input = document.getElementById('dbQ'); if (dbContextCurrent(context) && context.tab === 'console' && input) input.focus(); }, 100);
}

function dbRenderIdentity(context = dbContext) {
  const box = document.getElementById('dbIdentityInfo');
  if (!box || !context) return;
  const target = context.target, sql = dbIsSQL(target.type);
  const currentTable = sql ? context.sql && context.sql.table || '' : '';
  const currentKey = target.type === 'redis' ? context.redisEditor && context.redisEditor.key : '';
  const item = (label, value, kind) => `<div style="min-width:0;display:flex;align-items:center;gap:6px"><span class="d-note" style="margin:0;white-space:nowrap">${label}</span><code style="min-width:0;overflow-wrap:anywhere;user-select:text">${value ? esc(value) : '<span class="d-note">（未选择）</span>'}</code><button type="button" data-db-copy="${kind}" title="复制${label}" ${value ? '' : 'disabled'}>复制</button></div>`;
  box.innerHTML = `<div class="card" style="padding:8px 10px;margin:0 0 10px;background:var(--bg)"><div style="display:flex;flex-wrap:wrap;align-items:center;gap:6px 14px">
    ${item('连接名', target.name, 'connection')}${item(target.type === 'redis' ? 'Redis 库号' : '数据库 / Schema', target.dbName, 'database')}
    ${sql ? item('当前表', currentTable, 'table') : item('当前键', currentKey, 'key')}
  </div></div>`;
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
  if (!valid) document.querySelectorAll('#dbBody button,#dbBody select').forEach(button => { button.disabled = true; });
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
  return type === 'redis' ? [{ name: '选择模板…', query: '' }, { name: '连接测试', query: 'PING' }, { name: '读取字符串', query: 'GET example:key' }, { name: '查看类型', query: 'TYPE example:key' }, { name: '查看剩余时间', query: 'TTL example:key' }]
    : [{ name: '选择模板…', query: '' }, { name: '列出表', query: type === 'oracle' || type === 'dm' ? 'SELECT TABLE_NAME FROM USER_TABLES ORDER BY TABLE_NAME' : type === 'postgresql' || type === 'sqlserver' ? "SELECT TABLE_SCHEMA, TABLE_NAME\nFROM INFORMATION_SCHEMA.TABLES\nWHERE TABLE_SCHEMA NOT IN ('pg_catalog', 'information_schema')\nORDER BY 1, 2" : 'SHOW TABLES' }, { name: '查询示例', query: type === 'oracle' ? 'SELECT * FROM your_table WHERE ROWNUM <= 50' : type === 'sqlserver' ? 'SELECT TOP 50 *\nFROM your_table' : type === 'dm' ? 'SELECT * FROM your_table FETCH FIRST 50 ROWS ONLY' : 'SELECT *\nFROM your_table\nLIMIT 50' }, { name: '统计行数', query: 'SELECT COUNT(*) FROM your_table' }];
}
function dbApplyQueryTemplate(index) {
  if (!dbRequireContext(dbContext) || !dbCanRunConsole(dbContext.target.type)) return;
  const template = dbQueryTemplates(dbContext.target.type)[Number(index)]; if (!template || !template.query) return;
  document.getElementById('dbQ').value = template.query; dbContext.query = template.query;
}
function sqlHistoryScope(context) { return JSON.stringify([context.target.node, context.target.name]); }
function renderSQLHistory(context = dbContext) {
  const box = document.getElementById('dbQueryHistoryList');
  if (!box || !context || context.target.type === 'redis') return;
  const entries = readCommandHistory('sql', sqlHistoryScope(context));
  box.innerHTML = entries.length ? entries.map((query, index) => `<button type="button" onclick="restoreSQLHistory(${index})">${esc(query.replace(/\s+/g, ' ').slice(0, 180))}</button>`).join('') : '<div class="d-note">暂无记录</div>';
}
function restoreSQLHistory(index) {
  const context = dbContext;
  if (!context || !dbContextCurrent(context)) return;
  const query = readCommandHistory('sql', sqlHistoryScope(context))[index];
  if (query) { const input = document.getElementById('dbQ'); input.value = query; context.query = query; input.focus(); }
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

// Same rules as splitSQLStatements in the Agent: only MySQL has # comments and
// backslash escapes, only PostgreSQL has $tag$ quotes, only SQL Server [names].
function dbSplitSQL(script, type = 'mysql') {
  const mysql = type === 'mysql', postgres = type === 'postgresql', sqlServer = type === 'sqlserver', word = /[\w$\u0080-￿]/;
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

function dbQueryNeedsConfirmation(type, query) {
  if (type === 'redis') return /[\r\n]/.test(query) || !/^(GET|MGET|EXISTS|TYPE|TTL|PTTL|STRLEN|HGET|HGETALL|HMGET|HLEN|LRANGE|LLEN|SMEMBERS|SCARD|SISMEMBER|ZRANGE|ZRANGEBYSCORE|ZCARD|ZSCORE|SCAN|HSCAN|SSCAN|ZSCAN|PING|INFO|DBSIZE)\b/i.test(query);
  const statement = query.replace(/^(?:\s|--[^\n]*(?:\n|$)|#[^\n]*(?:\n|$)|\/\*[\s\S]*?\*\/)+/, '');
  if (/^SELECT\b/i.test(statement) && /\bINTO\b/i.test(statement)) return true;
  if (/^EXPLAIN\s+ANALYZE\b/i.test(statement)) return true;
  return !/^(SELECT|SHOW|DESCRIBE|DESC|EXPLAIN)\b/i.test(statement);
}

function dbInvalidateDataReads(context, invalidateTokens = false) {
  context.readTicket++; context.dataEpoch = (context.dataEpoch || 0) + 1;
  context.redis.getTicket = (context.redis.getTicket || 0) + 1; context.redis.scanTicket = (context.redis.scanTicket || 0) + 1;
  if (dbContextCurrent(context)) {
    [['dbTablesNote', '读取已暂停，请点击“刷新表”。'], ['dbSQLMessage', '读取已暂停，请刷新当前页。'], ['dbRedisMessage', '读取已取消，请重新扫描或查看键。']].forEach(([id, message]) => { const element = document.getElementById(id); if (element && element.textContent.startsWith('正在')) element.textContent = message; });
  }
  if (!invalidateTokens) return;
  if (context.sql) context.sql.rows.forEach(row => { row.row_token = ''; row.read_only_reason = '命令执行后请刷新数据'; });
  if (context.rowEditor) { context.rowEditor.token = ''; context.rowEditor.needsRead = true; context.rowEditor.message = '命令可能已修改数据库，草稿保留，请重新读取记录。'; }
  if (context.redisEditor) { context.redisEditor.token = ''; context.redisEditor.needsRead = true; context.redisEditor.message = '命令可能已修改数据库，草稿保留，请重新读取键。'; }
  if (dbContextCurrent(context)) { if (context.sql) dbRenderSQLRows(context); if (context.rowEditor) dbUpdateRowControls(context); if (context.redisEditor) dbUpdateRedisControls(context); }
}

function sqlPreviewText(s, limit = 2000) {
  if (s.length <= limit) return s;
  const cut = s.charCodeAt(limit - 1) >= 0xd800 && s.charCodeAt(limit - 1) <= 0xdbff ? limit - 1 : limit;
  return `${s.slice(0, cut)}…（共 ${s.length} 字符）`;
}

async function runDBQuery() {
  const context = dbContext;
  // Running a query needs the query operation, not the one that changes data.
  if (!dbRequireContext(context) || !dbCanRunConsole(context.target.type) || !document.getElementById('dbQ')) return;
  if (!dbTargetMatches(context.target)) { toast('目标连接已变化，请重新打开后重试。', true); return; }
  const q = document.getElementById('dbQ').value.trim();
  if (!q) return;
  if ((typeof TextEncoder !== 'undefined' ? new TextEncoder().encode(q).length : q.length) > 1048576) { toast('SQL 命令长度不能超过 1 MiB', true); return; }
  if (context.rowEditor && context.rowEditor.busy || context.redisEditor && context.redisEditor.busy) { toast('请等待当前数据操作完成。', true); return; }
  let statements = [q];
  if (context.target.type !== 'redis') {
    try { statements = dbSplitSQL(q, context.target.type); } catch (e) { toast(e.message, true); return; }
    if (!statements.length) { toast('请输入 SQL', true); return; }
  }
  const batch = statements.length > 1;
  if (batch && statements.length > 200) { toast('一次最多执行 200 条 SQL', true); return; }
  if (batch && !nodes.find(node => node.id === context.target.node)?.sql_batch) { toast('多条 SQL 事务需要先升级目标 Agent', true); return; }
  const mayWrite = statements.some(statement => dbQueryNeedsConfirmation(context.target.type, statement));
  if (context.activeReadQueries && (mayWrite || batch)) { toast('请等待正在执行的只读 SQL 完成，再执行写入或事务', true); return; }
  if (mayWrite && !confirm(`在 ${context.target.label} 执行以下${context.target.type === 'redis' ? '命令' : batch ? statements.length + ' 条 SQL（同一事务，失败全部回滚）' : 'SQL'}？\n${sqlPreviewText(q)}\n命令控制台可以修改数据，请核对目标与条件。`)) return;
  if (!mayWrite && !batch && context.target.type !== 'redis') return runDBReadQuery(context, q);
  dbInvalidateDataReads(context, mayWrite);
  const ticket = ++context.rawTicket, started = performance.now(); dbWriteBusy.add(context.target.key);
  document.getElementById('dbQueryRun').disabled = true;
  const box = document.getElementById('dbResult');
  box.innerHTML = '<div class="d-note">执行中…</div>';
  try {
    const body = { query: q }; if (context.target.revision) body.expected = context.target.revision; if (batch) body.batch = true;
    if (context.target.type !== 'redis') { rememberCommandHistory('sql', sqlHistoryScope(context), q); renderSQLHistory(context); }
    const d = await api('POST', context.target.base + '/query', body);
    if (!dbContextCurrent(context) || ticket !== context.rawTicket || box !== document.getElementById('dbResult')) return;
    const elapsed = Math.round(performance.now() - started);
    if (batch) {
      if (!Array.isArray(d.results) || d.results.length !== statements.length) throw new Error('Agent 返回的批量 SQL 结果不完整，请核查事务状态');
      context.rawResults = d.results.map(result => result.columns ? { columns: result.columns, rows: result.rows || [] } : { columns: ['结果'], rows: [[result.text || JSON.stringify(result)]] });
      context.rawResult = context.rawResults.at(-1);
      box.innerHTML = `<div class="d-note">${d.results.length} 条 SQL 已提交 · 耗时 ${elapsed} ms</div>` + d.results.map((result, index) =>
        `<section class="card" style="margin:8px 0;padding:10px"><strong>第 ${index + 1} 条</strong><pre style="white-space:pre-wrap;overflow-wrap:anywhere;margin:6px 0">${esc(sqlPreviewText(statements[index]))}</pre><div class="d-note">${result.columns ? context.rawResults[index].rows.length + ' 行' + (result.truncated ? '（结果已截断）' : '') : result.affected !== undefined ? '影响 ' + esc(result.affected) + ' 行' : '执行成功'}</div>${dbResultTools('raw', index)}${result.columns ? dbMatrixHtml(context.rawResults[index]) : textOutputHtml(result.text || JSON.stringify(result))}</section>`).join('');
    } else if (d.columns) {
      context.rawResults = [];
      context.rawResult = { columns: d.columns, rows: d.rows || [] };
      box.innerHTML = `<div class="d-note">${context.rawResult.rows.length} 行${d.truncated ? '（结果已截断）' : ''} · 耗时 ${elapsed} ms</div>${dbResultTools('raw')}${dbMatrixHtml(context.rawResult)}`;
    } else {
      context.rawResults = [];
      context.rawResult = { columns: ['结果'], rows: [[d.text || JSON.stringify(d)]] };
      box.innerHTML = `<div class="d-note">${d.affected !== undefined ? '影响 ' + esc(d.affected) + ' 行 · ' : ''}耗时 ${elapsed} ms</div>${dbResultTools('raw')}${textOutputHtml(d.text || JSON.stringify(d))}`;
    }
  } catch (e) {
    if (dbContextCurrent(context) && ticket === context.rawTicket) { context.rawResult = null; context.rawResults = []; box.innerHTML = textOutputHtml(e.message, true); }
  }
  finally { dbWriteBusy.delete(context.target.key); dbInvalidateDataReads(context, mayWrite); if (dbContextCurrent(context)) document.getElementById('dbQueryRun').disabled = false; }
}

async function runDBReadQuery(context, query) {
  if (dbWriteBusy.has(context.target.key)) { toast('该连接已有写入或事务正在执行', true); return; }
  if (context.activeReadQueries >= 64) { toast('同时最多执行 64 条只读 SQL', true); return; }
  const box = document.getElementById('dbResult');
  if (!box) return;
  const heading = esc(sqlPreviewText(query));
  const card = document.createElement('section');
  card.className = 'card';
  card.style.cssText = 'margin:8px 0;padding:10px';
  card.innerHTML = `<strong>${heading}</strong><div class="d-note">执行中…</div>`;
  box.prepend(card);
  context.activeReadQueries++;
  const updateCount = () => { if (dbContextCurrent(context)) { const count = document.getElementById('dbReadActive'); if (count) count.textContent = `并行查询 ${context.activeReadQueries}/64`; } };
  updateCount();
  const started = performance.now();
  try {
    const body = {query}; if (context.target.revision) body.expected = context.target.revision;
    rememberCommandHistory('sql', sqlHistoryScope(context), query); renderSQLHistory(context);
    const result = await api('POST', context.target.base + '/query', body);
    if (!dbContextCurrent(context) || !card.isConnected) return;
    const data = result.columns ? {columns:result.columns, rows:result.rows || []} : {columns:['结果'], rows:[[result.text || JSON.stringify(result)]]};
    const index = context.rawResults.push(data) - 1;
    context.rawResult = data;
    const elapsed = Math.round(performance.now() - started);
    card.innerHTML = `<strong>${heading}</strong><div class="d-note">${result.columns ? data.rows.length + ' 行' + (result.truncated ? '（结果已截断）' : '') : '执行成功'} · 耗时 ${elapsed} ms</div>${dbResultTools('raw', index)}${result.columns ? dbMatrixHtml(data) : textOutputHtml(result.text || JSON.stringify(result))}`;
  } catch (error) {
    if (dbContextCurrent(context) && card.isConnected) card.innerHTML = `<strong>${heading}</strong>${textOutputHtml(error.message, true)}`;
  } finally {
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
  pane.innerHTML = `<div class="responsive-toolbar" style="margin-bottom:8px"><label style="flex:1;min-width:0">表 <select id="dbTableSelect" onchange="dbChooseTable(this.value)" style="width:100%;max-width:100%"></select></label><button onclick="dbLoadTables()">刷新表</button></div>
    <div id="dbTablesNote" class="d-note"></div><div id="dbSQLControls"></div><div id="dbSQLMessage" role="status" class="d-note"></div><div id="dbSQLRows"></div><div id="dbRowEditor"></div>`;
  dbLoadTables();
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
    const select = document.getElementById('dbTableSelect');
    select.innerHTML = '<option value="">选择表…</option>' + context.tables.map(table => `<option value="${esc(table.name)}">${esc(table.name)}${table.type ? ' · ' + esc(table.type) : ''}</option>`).join('');
    document.getElementById('dbTablesNote').textContent = context.tables.length ? '共读取 ' + context.tables.length + ' 个表/视图' + (result.has_more || result.limited ? '（列表已截断，最多 1000 个；下拉仅包含已返回的表）' : '') : '当前连接下没有可浏览的表';
    const table = context.sql && context.tables.some(item => item.name === context.sql.table) ? context.sql.table : context.tables[0] && context.tables[0].name;
    if (table) { select.value = table; await dbChooseTable(table); }
  } catch (e) { if (dbContextCurrent(context) && ticket === context.readTicket) document.getElementById('dbTablesNote').textContent = '读取表失败：' + e.message; }
}

async function dbChooseTable(table) {
  const context = dbContext;
  if (!dbRequireContext(context) || dbWriteBusy.has(context.target.key) || !(context.tables || []).some(item => item.name === table)) return;
  const sql = context.sql = { table, columns: [], primary_key: [], rows: [], offset: 0, limit: 50, next: 0, has_more: false, history: [], filter_column: '', filter_op: 'eq', filter_value: '', sort_column: '', sort_desc: false, read_only_reason: '' };
  dbRenderIdentity(context);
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

function dbRenderSQLControls(context) {
  const sql = context.sql, options = sql.columns.map(column => `<option value="${esc(column.name)}">${esc(column.name)}</option>`).join('');
  document.getElementById('dbSQLControls').innerHTML = `<details style="margin:8px 0"><summary>列结构（${sql.columns.length} 列）</summary><div class="table-scroll"><table><thead><tr><th>列</th><th>类型</th><th>允许 NULL</th><th>主键</th><th>默认 / 生成</th></tr></thead><tbody>${sql.columns.map(column => `<tr><td>${esc(column.name)}</td><td>${esc(column.data_type)}</td><td>${column.nullable ? '是' : '否'}</td><td>${column.primary_key ? '是' : ''}</td><td>${column.generated ? '生成列' : column.has_default ? '有默认值' : ''}</td></tr>`).join('')}</tbody></table></div></details>
    <div class="form-grid" style="max-width:none"><div><label>筛选列</label><select id="dbFilterColumn" style="width:100%"><option value="">不筛选</option>${options}</select></div><div><label>条件</label><select id="dbFilterOp" style="width:100%"><option value="eq">等于</option><option value="contains">包含文本</option><option value="is_null">是 NULL</option><option value="not_null">不是 NULL</option></select></div><div><label>筛选值（原样字符串）</label><input id="dbFilterValue"></div><div><label>排序列</label><select id="dbSortColumn" style="width:100%"><option value="">默认</option>${options}</select><label><input id="dbSortDesc" type="checkbox" style="width:auto"> 降序</label></div></div>
    <div class="responsive-toolbar"><label>每页 <select id="dbPageLimit"><option>25</option><option selected>50</option><option>100</option></select></label><button onclick="dbSearchSQL()">查询数据</button><button onclick="dbReloadSQLRows()">刷新当前页</button>${dbCanWriteData() ? `<button id="dbInsertRowBtn" onclick="dbOpenRowEditor(-1)" ${sql.read_only_reason ? 'disabled' : ''}>新增行</button>` : ''}</div>`;
}

function dbRenderSQLRows(context) {
  const sql = context.sql, writable = dbCanWriteData() && !sql.read_only_reason && (sql.primary_key || []).length > 0;
  const insert = document.getElementById('dbInsertRowBtn'); if (insert) insert.disabled = !dbCanWriteData() || !!sql.read_only_reason || dbWriteBusy.has(context.target.key);
  context.dataResult = { columns: sql.columns.map(column => column.name), rows: sql.rows.map(row => sql.columns.map(column => row.values[column.name])) };
  const rows = sql.rows.map((row, index) => `<tr>${sql.columns.map(column => { const value = row.values[column.name]; return `<td class="jar" style="max-width:260px" title="${esc(value === null ? 'NULL' : value)}">${value === null ? '<em>NULL</em>' : value === '' ? '<span class="d-note">空字符串</span>' : esc(value)}</td>`; }).join('')}<td>${writable && row.row_token && !row.read_only_reason && !row.truncated ? `<button data-db-row="${index}" onclick="dbOpenRowEditor(Number(this.dataset.dbRow))">编辑</button><button class="danger" data-db-row="${index}" onclick="dbDeleteSQLRow(Number(this.dataset.dbRow))">删除</button>` : `<span class="d-note">${esc(row.read_only_reason || sql.read_only_reason || '只读')}</span>`}</td></tr>`).join('');
  document.getElementById('dbSQLRows').innerHTML = `${sql.read_only_reason ? '<div class="d-note" style="color:var(--warn)">' + esc(sql.read_only_reason) + '</div>' : ''}${dbResultTools('data')}<div class="table-scroll"><table id="dbDataTable"><thead><tr>${sql.columns.map(column => '<th>' + esc(column.name) + '</th>').join('')}<th>操作</th></tr></thead><tbody>${rows || '<tr><td colspan="' + (sql.columns.length + 1) + '">当前页没有数据</td></tr>'}</tbody></table></div>
    <div class="responsive-toolbar" style="margin:8px 0"><button id="dbPrevPage" onclick="dbSQLPage(-1)" ${sql.history.length ? '' : 'disabled'}>上一页</button><button id="dbNextPage" onclick="dbSQLPage(1)" ${sql.has_more && sql.next > sql.offset ? '' : 'disabled'}>下一页</button><span class="d-note" style="margin:0">从第 ${sql.offset + 1} 行开始，本页 ${sql.rows.length} 行${sql.has_more ? '，还有更多' : ''}</span></div>`;
}

async function dbLoadSQLRows(context, offset) {
  if (!dbRequireContext(context) || !context.sql || dbWriteBusy.has(context.target.key)) return false;
  const sql = context.sql, ticket = ++context.readTicket, started = performance.now();
  document.getElementById('dbSQLMessage').textContent = '正在查询…';
  try {
    const query = { op: 'rows', table: sql.table, offset, limit: sql.limit, sort_column: sql.sort_column, sort_desc: sql.sort_desc };
    if (sql.filter_column) Object.assign(query, { filter_column: sql.filter_column, filter_op: sql.filter_op, filter_value: sql.filter_value });
    const data = await dbDataRead(context, query);
    if (!dbContextCurrent(context) || context.sql !== sql || ticket !== context.readTicket) return false;
    dbApplySQLRows(sql, data); dbRenderSQLRows(context);
    document.getElementById('dbSQLMessage').textContent = '耗时 ' + Math.round(performance.now() - started) + ' ms';
    return true;
  } catch (e) { if (dbContextCurrent(context) && context.sql === sql && ticket === context.readTicket) document.getElementById('dbSQLMessage').textContent = '查询失败：' + e.message; return false; }
}
function dbSearchSQL() {
  const context = dbContext; if (!dbRequireContext(context) || !context.sql || dbWriteBusy.has(context.target.key)) return;
  Object.assign(context.sql, { filter_column: document.getElementById('dbFilterColumn').value, filter_op: document.getElementById('dbFilterOp').value, filter_value: document.getElementById('dbFilterValue').value, sort_column: document.getElementById('dbSortColumn').value, sort_desc: document.getElementById('dbSortDesc').checked, limit: Number(document.getElementById('dbPageLimit').value), history: [] });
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
    if (dbContextCurrent(context) && context.sql === sql) { toast('记录已删除'); await dbReloadSQLRows(); }
  } catch (e) { if (dbContextCurrent(context) && context.sql === sql) document.getElementById('dbSQLMessage').textContent = '删除失败：' + e.message + '；请重新读取列表后重试。'; }
}

function dbInitRedis(context) {
  document.getElementById('dbDataPane').innerHTML = `<div class="responsive-toolbar"><label style="flex:1;min-width:0">键匹配（SCAN）<input id="dbRedisPattern" value="*" style="display:block;width:100%;padding:6px"></label><button onclick="dbScanRedis(true)">搜索键</button>${dbCanWriteData() ? '<button onclick="dbNewRedisKey()">新增键</button>' : ''}</div>
    <div class="responsive-toolbar" style="margin-top:8px"><input id="dbRedisLookup" placeholder="精确键名（允许空键及空格）" style="flex:1;min-width:0;padding:6px"><button onclick="dbGetRedisKey(document.getElementById('dbRedisLookup').value)">查看键</button></div>
    <div id="dbRedisMessage" class="d-note" role="status"></div><div id="dbRedisKeys"></div><div id="dbRedisEditor"></div>`;
  dbScanRedis(true);
}

async function dbScanRedis(reset, cursor) {
  const context = dbContext;
  if (!dbRequireContext(context) || dbWriteBusy.has(context.target.key)) return;
  const state = context.redis, ticket = state.scanTicket = (state.scanTicket || 0) + 1;
  if (reset) { state.pattern = document.getElementById('dbRedisPattern').value; state.history = []; cursor = '0'; }
  if (cursor === undefined) cursor = state.cursor || '0';
  document.getElementById('dbRedisMessage').textContent = '正在扫描键…';
  try {
    const result = await dbDataRead(context, { op: 'scan', pattern: state.pattern, cursor, limit: 100 });
    if (!dbContextCurrent(context) || state.scanTicket !== ticket) return;
    state.keys = result.keys || []; state.cursor = String(cursor); state.next = String(result.cursor || '0');
    document.getElementById('dbRedisKeys').innerHTML = `<div class="table-scroll"><table><thead><tr><th>键</th><th>类型</th><th></th></tr></thead><tbody>${state.keys.map((item, index) => `<tr><td style="max-width:300px;overflow-wrap:anywhere;white-space:normal">${item.key === '' ? '<em>空键 ""</em>' : esc(JSON.stringify(item.key))}</td><td>${esc(item.type || '')}</td><td><button data-db-key-index="${index}" onclick="dbOpenScannedKey(Number(this.dataset.dbKeyIndex))">查看</button></td></tr>`).join('') || '<tr><td colspan="3">本次扫描没有匹配的键</td></tr>'}</tbody></table></div>
      <div class="responsive-toolbar" style="margin:8px 0"><button onclick="dbRedisPage(-1)" ${state.history.length ? '' : 'disabled'}>上一页</button><button id="dbRedisNext" onclick="dbRedisPage(1)" ${state.next !== '0' ? '' : 'disabled'}>继续扫描</button><span class="d-note" style="margin:0">${state.next === '0' ? '本轮扫描结束' : '还有扫描游标；空页也可继续'}。键在扫描期间可能变化或重复。</span></div>`;
    document.getElementById('dbRedisMessage').textContent = '本次返回 ' + state.keys.length + ' 个键' + (result.skipped_binary_or_large_keys ? '；跳过 ' + result.skipped_binary_or_large_keys + ' 个无法安全表示或过大的键。' : '');
  } catch (e) { if (dbContextCurrent(context) && state.scanTicket === ticket) document.getElementById('dbRedisMessage').textContent = '扫描失败：' + e.message; }
}
function dbRedisPage(direction) {
  const context = dbContext; if (!dbRequireContext(context) || dbWriteBusy.has(context.target.key)) return;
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
    const readonly = data.exists && (data.read_only || data.truncated || !data.row_token || !['string', 'hash', 'list', 'set', 'zset'].includes(data.key_type));
    if (preserveDraft && previous && previous.key === key) {
      previous.token = data.row_token || ''; previous.original = data; previous.isNew = !data.exists;
      if (!data.exists && previous.ttlMode === 'keep') previous.ttlMode = 'persist';
      previous.needsRead = !!readonly; previous.readOnly = !!readonly;
      previous.message = readonly ? '当前键不能安全修改；已保留草稿。' : !data.exists ? '键已不存在，草稿保留；保存会新建此键。' : '键已重新读取，草稿保留。当前数据库值：\n' + JSON.stringify(data.key_type === 'string' ? data.value : dbRedisEntries(data.key_type, data.entries), null, 2);
      if (data.exists && data.key_type !== previous.keyType) { previous.needsRead = true; previous.message = '键的类型已变化，请重新打开该键；当前草稿仍保留。'; }
      dbRenderRedisEditor(context);
    } else {
      context.redisEditor = { isNew: !data.exists, key, keyType: data.exists ? data.key_type : 'string', value: data.value == null ? '' : String(data.value), entries: JSON.stringify(dbRedisEntries(data.key_type, data.entries), null, 2), token: data.row_token || '', original: data, ttlMode: data.exists ? 'keep' : 'persist', ttlValue: '', busy: false, needsRead: !!readonly, readOnly: !!readonly, message: readonly ? (data.warning || data.note || data.read_only_reason || (data.truncated ? '内容已截断，仅可查看，不能安全修改。' : '该类型或内容暂不支持安全修改。')) : data.exists ? '' : '键不存在，可以新建；若其它客户端抢先创建，保存将被拒绝。' };
      dbRenderRedisEditor(context);
    }
    dbRenderIdentity(context);
    document.getElementById('dbRedisMessage').textContent = '';
    if (reveal && !preserveDraft) dbRevealEditor('dbRedisEditor', data.exists ? '#dbRedisEditValue' : '#dbRedisEditKey');
  } catch (e) { if (dbContextCurrent(context) && context.redis.getTicket === ticket) document.getElementById('dbRedisMessage').textContent = '读取失败：' + e.message; }
}

function dbNewRedisKey() {
  const context = dbContext; if (!dbRequireContext(context, true)) return;
  context.redis.getTicket = (context.redis.getTicket || 0) + 1;
  context.redisEditor = { isNew: true, key: '', keyType: 'string', value: '', entries: '', token: '', original: { exists: false }, ttlMode: 'persist', ttlValue: '', busy: false, needsRead: false, readOnly: false, message: '仅创建不存在的键，不会覆盖同名现有键。空键和空字符串值均有效。' };
  dbRenderIdentity(context);
  dbRenderRedisEditor(context);
  dbRevealEditor('dbRedisEditor', '#dbRedisEditKey');
}

function dbRenderRedisEditor(context) {
  const editor = context.redisEditor; if (!editor || !dbContextCurrent(context)) return;
  const readOnly = editor.readOnly || !dbCanWriteData();
  document.getElementById('dbRedisEditor').innerHTML = `<div class="card" style="margin-top:12px"><h3>${editor.isNew ? '新增 Redis 键' : 'Redis 键值'}</h3><div class="d-note">当前类型：${esc(editor.original.key_type || '新建')} · TTL：${editor.original.exists ? editor.original.ttl === -1 ? '永久' : editor.original.ttl + ' 秒' : '键不存在'}${editor.original.size !== undefined ? ' · 大小/成员数：' + esc(editor.original.size) : ''}</div>
    ${editor.original.binary ? '<details><summary>二进制值（Base64，只读）</summary><pre style="white-space:pre-wrap;overflow-wrap:anywhere">' + esc(JSON.stringify(editor.original.base64_values || [], null, 2)) + '</pre></details>' : ''}
    <div id="dbRedisFullKey" class="d-note" style="overflow-wrap:anywhere">完整键名：${esc(JSON.stringify(editor.key))}</div>
    <fieldset id="dbRedisFields" style="border:0"><div class="form-grid" style="max-width:none"><div><label>键名（原样保留空格，可为空）</label><input id="dbRedisEditKey" oninput="dbRedisFieldChanged(this)" ${editor.isNew ? '' : 'readonly'}></div><div><label>类型</label><select id="dbRedisEditType" onchange="dbRedisTypeChanged()" style="width:100%" ${editor.isNew ? '' : 'disabled'}>${['string', 'hash', 'list', 'set', 'zset'].map(type => `<option value="${type}">${type}</option>`).join('')}</select></div></div>
    <label style="display:block;margin:8px 0">${editor.keyType === 'string' ? '字符串值（可为空）' : '集合内容：JSON 数组；保存将替换整个键值，不是追加。'}</label><textarea id="dbRedisEditValue" rows="6" oninput="dbRedisFieldChanged(this)" style="width:100%;font-family:ui-monospace,monospace" ${readOnly ? 'readonly' : ''}></textarea>
    ${editor.keyType === 'string' ? '' : `<div class="d-note">${editor.keyType === 'hash' ? '示例 [{"field":"name","value":"Alice"}]' : editor.keyType === 'zset' ? '示例 [{"value":"member","score":"1.5"}]' : '示例 [{"value":"item"}]'}；所有值与分数均用字符串，集合至少包含一个条目。</div>`}
    <div class="responsive-toolbar" style="margin:8px 0"><label>有效期 <select id="dbRedisTTLMode" onchange="dbRedisFieldChanged()">${editor.isNew ? '' : '<option value="keep">保留剩余 TTL</option>'}<option value="persist">永久</option><option value="seconds">设置秒数</option></select></label><input id="dbRedisTTLValue" inputmode="numeric" placeholder="正整数秒" oninput="dbRedisFieldChanged()" style="width:130px;max-width:100%"></div></fieldset>
    <div class="responsive-toolbar">${dbCanWriteData() ? `<button id="dbRedisSaveBtn" class="primary" onclick="dbSaveRedis()">${editor.isNew ? '创建键' : '保存完整键值'}</button>${editor.isNew ? '' : '<button id="dbRedisExpireBtn" onclick="dbExpireRedis()">仅修改有效期</button><button id="dbRedisDeleteBtn" class="danger" onclick="dbDeleteRedis()">删除此键</button>'}` : ''}<button id="dbRedisReloadBtn" onclick="dbReloadRedisDraft()">重新读取键</button></div><div id="dbRedisEditorMessage" class="d-note" role="status" style="white-space:pre-wrap;margin-top:8px"></div></div>`;
  document.getElementById('dbRedisEditKey').value = editor.key; editor.keyInputValue = document.getElementById('dbRedisEditKey').value; document.getElementById('dbRedisEditType').value = editor.keyType;
  document.getElementById('dbRedisEditValue').value = editor.keyType === 'string' ? editor.value : editor.entries;
  editor.valueInputValue = document.getElementById('dbRedisEditValue').value;
  document.getElementById('dbRedisTTLMode').value = editor.ttlMode; document.getElementById('dbRedisTTLValue').value = editor.ttlValue;
  dbUpdateRedisControls(context);
}
function dbRedisFieldChanged(input) {
  const context = dbContext, editor = context && context.redisEditor; if (!editor || editor.busy) return;
  if (editor.isNew) {
    const value = document.getElementById('dbRedisEditKey').value;
    if (input && input.id === 'dbRedisEditKey' || value !== editor.keyInputValue) { editor.key = value; editor.keyInputValue = value; document.getElementById('dbRedisFullKey').textContent = '完整键名：' + JSON.stringify(value); }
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
    toast(op === 'delete' ? '键已删除' : 'Redis 数据已保存'); editor.busy = false; editor.needsRead = true; editor.message = '操作成功，正在重新读取键以获取最新内容。';
    await dbGetRedisKey(editor.key, false, false); await dbScanRedis(false);
  } catch (e) { editor.needsRead = true; editor.message = '操作失败：' + e.message + '\n草稿已保留，请重新读取键后核对再操作。'; }
  finally { editor.busy = false; if (dbContextCurrent(context) && context.redisEditor === editor) dbUpdateRedisControls(context); }
}
function dbSaveRedis() { return dbRedisWrite('set'); }
function dbDeleteRedis() { return dbRedisWrite('delete'); }
function dbExpireRedis() { return dbRedisWrite('expire'); }
