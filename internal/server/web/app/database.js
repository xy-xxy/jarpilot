// ---- 数据库连接（每类可多条）----
let dbList = [], dbFor = null, dbStatus = {}, dbAddOpen = false, dbEditName = null;
let dbProxyPanelOpen = false, dbProxyList = [];
let dbLoadTicket = 0, dbOpenTicket = 0, dbEditor = null, dbConsoleName = null, dbConsoleType = null, dbContext = null, dbSession = 0;
const dbPingBusy = new Set(), dbWriteBusy = new Set();
const DB_PORTS = { redis: 6379, mysql: 3306, mariadb: 3306, postgresql: 5432, oracle: 1521, sqlserver: 1433, dm: 5236, sqlite: 0, mongodb: 27017, cache: 1972 };

const DB_TYPE_NAMES = { redis: 'Redis', mysql: 'MySQL', mariadb: 'MariaDB', postgresql: 'PostgreSQL', oracle: 'Oracle', sqlserver: 'SQL Server', dm: '达梦 DM8', sqlite: 'SQLite', mongodb: 'MongoDB', cache: 'InterSystems Caché' };
const DB_NAME_HINTS = {
  redis: '填库号，默认 0',
  mysql: '填数据库名',
  mariadb: '填数据库名',
  postgresql: '填数据库名，留空为 postgres；可视化数据显示该账号默认模式（通常是 public）里的表',
  oracle: '填服务名或 SID',
  sqlserver: '填数据库名，留空为该账号的默认库；命名实例请填它实际监听的端口',
  dm: '填 Schema，可留空',
  sqlite: '填目标机器上已存在的 SQLite 文件绝对路径（如 /opt/app/data.db 或 D:\\app\\data.db），不会自动新建空文件',
  mongodb: '填数据库名，留空默认 admin',
  cache: '填 Namespace（如 USER、DHC-APP），可留空；供连通探测与临时端口代理使用'
};
const DB_SQL_TYPES = ['mysql', 'mariadb', 'postgresql', 'oracle', 'sqlserver', 'dm', 'sqlite'];
// Agents older than 0.64.0 do not report their types.
function dbSupportedTypes(node) { return node && Array.isArray(node.db_types) && node.db_types.length ? node.db_types : ['redis', 'mysql', 'oracle', 'dm']; }
function dbIsSQL(type) { return DB_SQL_TYPES.includes(type); }
function dbTypeName(type) { return DB_TYPE_NAMES[type] || type; }
function dbAdmin() { return canManage(); }
function dbCanCheckConnection() { return roleMenuAllowed('database'); }
function dbCanAddConnection() { return assignedRoleAction('database.manage', dbAdmin() || myRole === 'developer'); }
function dbCanEditConnection(type) {
  if (type === 'sqlite' && myRole === 'developer') return false;
  return dbCanAddConnection();
}
function dbCanWriteData() { return assignedRoleAction('database.manage', dbAdmin() || myRole === 'developer'); }
// As the server allows: the developer role runs SQL only, never Redis or MongoDB commands.
function dbCanRunConsole(type) {
  if (type === 'cache') return false;
  if (type === 'sqlite' && nodes.find(item => item.id === selId)?.arch === '386') return false;
  return assignedRoleAction('database.query', dbAdmin() || myRole === 'developer') && (myRole !== 'developer' || dbIsSQL(type));
}
// Removing a connection: the developer role adds and edits connections but may not remove them.
function dbCanRemoveConnection() { return assignedRoleAction('database.manage', dbAdmin()) && myRole !== 'developer'; }
function dbCanProxy() { return roleMenuAllowed('database') && assignedRoleAction('database.proxy', myRole === 'admin') && !nodes.find(item => item.id === selId)?.child; }
function dbIdentity(conn) { return JSON.stringify([conn.name, conn.type, conn.host || '', conn.port || 0, conn.user || '', conn.db_name || '', conn.revision || '']); }
function dbTarget(nodeId, conn) {
  const node = nodes.find(item => item.id === nodeId);
  return { node: nodeId, name: conn.name, type: conn.type, dbName: conn.db_name || '', revision: conn.revision || '', identity: dbIdentity(conn),
    key: JSON.stringify([nodeId, conn.name, conn.revision || dbIdentity(conn)]),
    label: (node && (node.label || node.name) || nodeId) + ' / ' + conn.name,
    base: '/api/nodes/' + encodeURIComponent(nodeId) + '/db/' + encodeURIComponent(conn.name) };
}
function dbTargetMatches(target) {
  if (!target || target.node !== selId || dbFor !== target.node) return false;
  const conn = dbList.find(item => item.name === target.name);
  return !!(conn && dbIdentity(conn) === target.identity);
}
function dbWriteAllowed(target, notify = true) {
  const node = target && nodes.find(item => item.id === target.node);
  const error = !dbCanRemoveConnection() ? '当前账号无权删除数据库连接。' : !target || target.node !== selId ? '目标机器已变化，请重新打开连接。'
    : !node || !node.online ? '目标节点已离线。' : dbWriteBusy.has(target.key) ? '该连接已有操作正在执行，请稍候。' : '';
  if (error && notify) toast(error, true);
  return !error;
}

async function loadDBs() {
  const id = selId, ticket = ++dbLoadTicket, n = nodes.find(x => x.id === id);
  if (dbFor !== id) { dbList = []; dbFor = id; dbEditor = null; dbAddOpen = false; dbEditName = null; dbProxyPanelOpen = false; }
  if (!n || !n.online) { dbList = []; renderDBs(); return false; }
  let success = true;
  try {
    const d = await api('GET', '/api/nodes/' + encodeURIComponent(id) + '/db');
    if (id !== selId || ticket !== dbLoadTicket) return false;
    dbList = d.conns || [];
  } catch (e) { if (id !== selId || ticket !== dbLoadTicket) return false; success = false; toast('读取数据库连接失败：' + e.message, true); }
  renderDBs();
  if (dbProxyPanelOpen) renderDBProxyPanel();
  dbUpdateContextStatus();
  if (success && dbCanCheckConnection()) dbList.forEach(c => pingDB(c.name, id));
  return success;
}

async function pingDB(name, nodeId = selId) {
  const conn = dbFor === nodeId && dbList.find(item => item.name === name);
  if (!dbCanCheckConnection() || !conn || nodeId !== selId) return;
  const target = dbTarget(nodeId, conn);
  if (!nodes.some(node => node.id === nodeId && node.online) || dbPingBusy.has(target.key)) return;
  dbPingBusy.add(target.key);
  try {
    dbStatus[target.key] = await api('GET', target.base + '/ping' + (target.revision ? '?expected=' + encodeURIComponent(target.revision) : ''));
  } catch (e) { dbStatus[target.key] = { ok: false, error: e.message }; }
  finally { dbPingBusy.delete(target.key); if (dbTargetMatches(target)) renderDBs(); }
}

function renderDBs() {
  const w = document.getElementById('dbWrap');
  if (!w || dbFor !== selId) return;
  if (w.dataset.node !== selId) {
    w.dataset.node = selId;
    w.innerHTML = '<div class="card"><div class="panel-head"><h2>数据库连接 <span id="dbConnectionCount" class="card-count"></span></h2><div class="panel-actions"><button data-icon="↻" onclick="loadDBs()">刷新</button><button id="dbProxyToggle" data-role-action="database.proxy" onclick="toggleDBProxyPanel()">端口代理</button><button id="dbAddConnectionBtn" class="primary" onclick="toggleDBAdd()">＋ 添加连接</button></div></div><div id="dbProxyPanel" hidden></div><div id="dbConnectionForm"></div><div id="dbConnectionRows"></div></div>';
  }
  document.getElementById('dbConnectionCount').textContent = dbList.length ? dbList.length + ' 个' : '';
  document.getElementById('dbAddConnectionBtn').hidden = !dbCanAddConnection();
  document.getElementById('dbProxyToggle').hidden = !dbCanProxy();
  const rows = dbList.map(c => {
    const target = dbTarget(selId, c), st = dbStatus[target.key];
    const tag = !st ? `<span class="tag stopped">${dbCanCheckConnection() ? '探测中…' : '未探测'}</span>`
      : st.ok ? `<span class="tag ok">连通${st.latency_ms != null ? ' ' + st.latency_ms + 'ms' : ''}</span>`
        : `<span class="tag FAIL" title="${esc(st.error || '')}">不可达</span>`;
    const ver = st && st.ok && st.version ? `<span style="color:var(--muted);font-size:11px"> ${esc(st.version)}</span>` : '';
    const problem = st && !st.ok ? `<div style="font-size:11px;color:var(--bad);max-width:260px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis" title="${esc(st.error || '')}">${esc(st.error || '连接失败')}</div>` : '';
    return `<tr>
      <td><strong>${esc(c.name)}</strong> <span class="tag ${c.type === 'redis' ? 'ok' : 'running'}" style="font-size:11px">${esc(dbTypeName(c.type))}</span></td>
      <td class="jar">${c.type === 'sqlite' ? esc(c.db_name || '—') : `${esc(c.host)}:${c.port}${c.db_name ? '/' + esc(c.db_name) : ''}`}</td>
      <td>${tag}${ver}${problem}</td>
      <td>
        ${c.type === 'cache' ? '<span class="d-note" style="margin:0 6px 0 0">仅探测/代理</span>' : `<button data-db-node="${esc(selId)}" data-db-name="${esc(c.name)}" data-db-action="open" onclick="dbConnectionAction(this)">查询</button>`}
        ${dbCanCheckConnection() ? `<button data-db-node="${esc(selId)}" data-db-name="${esc(c.name)}" data-db-action="ping" onclick="dbConnectionAction(this)">测试</button>` : ''}
        ${dbCanEditConnection(c.type) ? `<button data-db-node="${esc(selId)}" data-db-name="${esc(c.name)}" data-db-action="edit" onclick="dbConnectionAction(this)">编辑</button>` : ''}
        ${dbCanRemoveConnection() ? `<button class="danger" data-db-node="${esc(selId)}" data-db-name="${esc(c.name)}" data-db-action="remove" onclick="dbConnectionAction(this)">删除</button>` : ''}
      </td></tr>`;
  }).join('');
  document.getElementById('dbConnectionRows').innerHTML = rows ? `<div class="table-scroll"><table><thead><tr><th>连接</th><th>地址</th><th>状态</th><th>操作</th></tr></thead><tbody>${rows}</tbody></table></div>` : dbAddOpen ? '' : '<div class="empty-guide"><p>这台机器还没有数据库连接。连接由该机器的 Agent 发起，可访问只允许本机连接的 Redis、MySQL、MariaDB、PostgreSQL、Oracle、SQL Server、达梦、SQLite、MongoDB 和 Caché。</p></div>';
  document.getElementById('dbConnectionForm').hidden = !dbCanAddConnection() || !dbAddOpen;
  const proxyPanel = document.getElementById('dbProxyPanel');
  if (proxyPanel && proxyPanel.hidden !== !dbProxyPanelOpen) { proxyPanel.hidden = !dbProxyPanelOpen; if (dbProxyPanelOpen) renderDBProxyPanel(); }
}

function toggleDBProxyPanel() {
  if (!dbCanProxy() || !selId) return;
  dbProxyPanelOpen = !dbProxyPanelOpen;
  const panel = document.getElementById('dbProxyPanel');
  panel.hidden = !dbProxyPanelOpen;
  if (dbProxyPanelOpen) { renderDBProxyPanel(); loadDBProxies(); }
}

function renderDBProxyPanel() {
  const panel = document.getElementById('dbProxyPanel');
  if (!panel || !dbProxyPanelOpen) return;
  const previous = document.getElementById('dbProxyConnection')?.value;
  const allowed = document.getElementById('dbProxyAllowed')?.value || '';
  const proxyConns = dbList.filter(conn => conn.type !== 'sqlite');
  const sqliteOnly = dbList.length > 0 && !proxyConns.length;
  panel.innerHTML = `<div style="border:1px solid var(--border);border-radius:10px;padding:12px;margin:10px 0;background:var(--filebox)">
    <strong>临时数据库端口代理</strong><p class="d-note">每条代理使用独立随机端口；10 分钟无数据或运行满 2 小时自动关闭，重启控制端也会关闭。客户端仍需使用数据库账号认证。</p>
    <div class="form-grid"><div><label>本次代理的已配置连接</label><select id="dbProxyConnection" ${proxyConns.length ? '' : 'disabled'}>${proxyConns.length ? proxyConns.map(conn => `<option value="${esc(conn.name)}">${esc(conn.name)} · ${esc(conn.type)} · ${esc(conn.host)}:${conn.port}</option>`).join('') : sqliteOnly ? '<option value="">SQLite 为本地文件数据库，无网络端口可代理</option>' : ''}</select>${sqliteOnly ? '<div class="f-hint">SQLite 为本地文件无网络端口，不支持开启网络端口代理。</div>' : ''}</div>
    <div><label>允许连接的客户端 IP / 网段（逗号分隔）</label><input id="dbProxyAllowed" placeholder="例如 192.168.2.30,192.168.3.0/24" value="${esc(allowed)}"></div></div>
    <div class="responsive-toolbar"><button class="primary" type="button" onclick="startDBProxy()" ${proxyConns.length ? '' : 'disabled'}>开启代理</button><button type="button" onclick="loadDBProxies()">刷新代理</button></div>
    <div id="dbProxyRows" style="margin-top:8px"></div></div>`;
  if (previous && proxyConns.some(conn => conn.name === previous)) document.getElementById('dbProxyConnection').value = previous;
  renderDBProxyRows();
}

function renderDBProxyRows() {
  const box = document.getElementById('dbProxyRows');
  if (!box) return;
  const current = dbProxyList.filter(item => item.node_id === selId);
  box.innerHTML = current.length ? `<div class="table-scroll"><table><thead><tr><th>连接</th><th>本次代理地址</th><th>允许连接的客户端 IP / 网段</th><th>状态</th><th>操作</th></tr></thead><tbody>${current.map(item => {
    const host = !location.hostname || ['localhost','127.0.0.1','::1'].includes(location.hostname) ? '控制端局域网IP' : location.hostname;
    const allowed = Array.isArray(item.allowed) ? item.allowed : [];
    const lifetime = item.expires_at ? ` · 最长剩余 ${Math.max(0,Math.ceil((new Date(item.expires_at).getTime()-Date.now())/60000))} 分钟` : '';
    return `<tr><td>${esc(item.connection)}</td><td>${esc(host)}:${item.port}</td><td style="overflow-wrap:anywhere">${allowed.length ? allowed.map(value => esc(value)).join('<br>') : '—'}</td><td>${item.clients || 0}/64 个客户端 · 空闲剩余 ${Math.max(0,item.idle_seconds || 0)} 秒${lifetime}</td><td><button class="danger" type="button" data-proxy-id="${esc(item.id)}" onclick="stopDBProxy(this.dataset.proxyId)">关闭</button></td></tr>`;
  }).join('')}</tbody></table></div>` : '<div class="d-note">当前机器没有运行中的代理</div>';
}

async function loadDBProxies(periodic = false) {
  if (!dbCanProxy() || !dbProxyPanelOpen) return;
  try { const result = await api('GET','/api/db-proxy'); dbProxyList = result.proxies || []; if (!(periodic && selectingIn(document.getElementById('dbProxyPanel')))) renderDBProxyRows(); }
  catch (e) { toast('读取代理状态失败：' + e.message,true); }
}
setInterval(() => { if (dbProxyPanelOpen && selId && dbCanProxy() && !selectingIn(document.getElementById('dbProxyPanel'))) loadDBProxies(true); }, 10000);

async function startDBProxy() {
  if (!dbCanProxy() || !dbProxyPanelOpen || !selId) return;
  const nodeID = selId, connection = document.getElementById('dbProxyConnection').value;
  const allowed = document.getElementById('dbProxyAllowed').value.split(/[,;\n]+/).map(item => item.trim()).filter(Boolean);
  if (!connection || !allowed.length) { toast('请选择数据库连接并填写允许访问的客户端 IP 或网段',true); return; }
  try {
    const item = await api('POST','/api/db-proxy',{node_id:nodeID,connection,allowed});
    toast(`已开启 ${connection} 代理，控制端随机端口 ${item.port}`);
    if (selId === nodeID) await loadDBProxies();
  } catch (e) { toast('开启数据库代理失败：' + e.message,true); }
}

async function stopDBProxy(id) {
  if (!dbCanProxy() || !id) return;
  try { await api('DELETE','/api/db-proxy?id='+encodeURIComponent(id)); toast('数据库代理已关闭'); await loadDBProxies(); }
  catch (e) { toast('关闭数据库代理失败：' + e.message,true); }
}

async function dbConnectionAction(button) {
  if (button.dataset.dbNode !== selId || dbFor !== selId) return;
  const conn = dbList.find(item => item.name === button.dataset.dbName); if (!conn) return;
  if (button.dataset.dbAction === 'open') {
    const node = selId, name = conn.name, ticket = ++dbOpenTicket, session = ++dbSession;
    dbContext = null; document.getElementById('dbTitle').textContent = '数据库 · ' + conn.name;
    openDrawer('dbDrawer'); document.getElementById('dbBody').innerHTML = '<div class="d-note">正在读取连接信息…</div>';
    const success = await loadDBs();
    const current = dbFor === node && dbList.find(item => item.name === name);
    if (node === selId && ticket === dbOpenTicket && session === dbSession && document.getElementById('dbDrawer').classList.contains('open')) {
      if (success && current) openDBConsole(current.name, current.type);
      else document.getElementById('dbBody').innerHTML = '<div class="d-note">未能读取当前连接信息，请关闭后刷新连接列表重试。</div>';
    }
  }
  else if (button.dataset.dbAction === 'ping') pingDB(conn.name);
  else if (button.dataset.dbAction === 'edit') editDB(conn.name);
  else if (button.dataset.dbAction === 'remove') removeDB(conn.name);
}

function toggleDBAdd() {
  if (!dbCanAddConnection()) return;
  if (dbAddOpen) { closeDBEditor(); return; }
  dbEditName = null; dbEditor = { node: selId, target: null, busy: false }; dbAddOpen = true;
  document.getElementById('dbConnectionForm').innerHTML = dbAddForm(); renderDBs();
}

function closeDBEditor() { if (dbEditor && dbEditor.busy) return; dbAddOpen = false; dbEditName = null; dbEditor = null; renderDBs(); }

function dbAddForm(edit) {
  const devNoSQLite = myRole === 'developer';
  const rawSupported = dbSupportedTypes(nodes.find(node => node.id === selId));
  const supported = devNoSQLite ? rawSupported.filter(type => type !== 'sqlite') : rawSupported;
  const defaultType = supported.includes('redis') ? 'redis' : (supported[0] || 'redis');
  const c = edit || { type: defaultType, port: DB_PORTS[defaultType] ?? 6379 };
  const isSQLite = c.type === 'sqlite';
  const types = Object.keys(DB_TYPE_NAMES).filter(type => (!devNoSQLite || type !== 'sqlite') && (supported.includes(type) || type === c.type));
  const missing = Object.keys(DB_TYPE_NAMES).filter(type => (!devNoSQLite || type !== 'sqlite') && !types.includes(type));
  const typeOption = type => `<option value="${type}" ${c.type === type ? 'selected' : ''}>${DB_TYPE_NAMES[type]}</option>`;
  return `<section class="form-sec"><h3>${edit ? '编辑连接 ' + esc(edit.name) : '添加连接'}</h3><div class="form-grid">
    <div><label for="db_name">连接名 *</label><input id="db_name" value="${esc(c.name || '')}" placeholder="prod-redis"></div>
    <div><label for="db_type">类型</label>
      <select id="db_type" onchange="dbTypeChanged()">${types.map(typeOption).join('')}</select>${devNoSQLite ? '<div class="f-hint">SQLite 本地文件连接仅限管理员配置</div>' : ''}${missing.length ? `<div class="f-hint">${missing.map(dbTypeName).join('、')} 需升级目标 Agent</div>` : ''}</div>
    <div id="db_host_wrap" ${isSQLite ? 'hidden' : ''}><label for="db_host">主机 *</label><input id="db_host" value="${esc(isSQLite ? (c.host || '') : (c.host || '127.0.0.1'))}"></div>
    <div id="db_port_wrap" ${isSQLite ? 'hidden' : ''}><label for="db_port">端口 *</label><input type="number" id="db_port" value="${isSQLite ? 0 : (c.port || DB_PORTS[c.type] || 6379)}"></div>
    <div id="db_user_wrap" ${isSQLite ? 'hidden' : ''}><label for="db_user">用户名</label><input id="db_user" value="${esc(c.user || '')}"></div>
    <div id="db_pass_wrap" ${isSQLite ? 'hidden' : ''}><label for="db_pass">密码</label><input type="password" id="db_pass" value="" ${edit ? 'disabled' : ''}>
      ${edit ? '<label style="font-weight:400;font-size:12px;margin-top:4px"><input type="checkbox" id="db_passset" onchange="document.getElementById(\'db_pass\').disabled=!this.checked;document.getElementById(\'db_pass\').value=\'\'"> 修改密码（勾选后输入新密码，留空=清空）</label>' : ''}${edit ? '' : '<div class="f-hint">留空表示无密码</div>'}</div>
    <div class="f-wide"><label id="db_dbname_label" for="db_dbname">${isSQLite ? '数据库文件绝对路径 *' : '库 / 模式'}</label><input id="db_dbname" value="${esc(c.db_name || '')}"><div id="db_dbname_hint" class="f-hint">${esc(DB_NAME_HINTS[c.type] || '')}</div></div>
  </div>
  <div id="dbConnectionMessage" role="status" class="err-text"></div>
  <div class="responsive-toolbar" style="margin-bottom:10px"><button class="primary" onclick="saveDB()">${edit ? '保存' : '添加'}</button><button onclick="closeDBEditor()">取消</button><span class="d-note" style="margin:0">密码存于该机器的 Agent 数据目录</span></div></section>`;
}

function dbTypeChanged() {
  const type = document.getElementById('db_type').value, isSQLite = type === 'sqlite';
  ['db_host_wrap', 'db_port_wrap', 'db_user_wrap', 'db_pass_wrap'].forEach(id => {
    const el = document.getElementById(id);
    if (el) el.hidden = isSQLite;
  });
  if (!isSQLite) {
    const host = document.getElementById('db_host');
    if (host && !host.value.trim()) host.value = '127.0.0.1';
  }
  document.getElementById('db_port').value = DB_PORTS[type] ?? 0;
  const label = document.getElementById('db_dbname_label');
  if (label) label.textContent = isSQLite ? '数据库文件绝对路径 *' : '库 / 模式';
  document.getElementById('db_dbname_hint').textContent = DB_NAME_HINTS[type] || '';
}

function editDB(name) {
  const c = dbList.find(x => x.name === name);
  if (!c || !dbCanEditConnection(c.type)) return;
  dbEditName = name; dbAddOpen = true; dbEditor = { node: selId, target: dbTarget(selId, c), busy: false };
  document.getElementById('dbConnectionForm').innerHTML = dbAddForm(c); renderDBs();
}

async function saveDB() {
  const editor = dbEditor;
  if (!editor || editor.busy || editor.node !== selId || (editor.target ? !dbCanEditConnection(editor.target.type) : !dbCanAddConnection())) return;
  if (!nodes.some(node => node.id === editor.node && node.online)) { toast('目标节点已离线。', true); return; }
  if (editor.target && !dbTargetMatches(editor.target)) { toast('连接配置已变化，请重新打开连接设置。', true); return; }
  if (editor.target && dbWriteBusy.has(editor.target.key)) { toast('该连接已有操作正在执行，请稍候。', true); return; }
  if (editor.target && myRole === 'developer' && !editor.target.revision) { toast('当前 Agent 不支持安全编辑连接，请升级 Agent。', true); return; }
  const name = v('db_name');
  if (!name) { toast('连接名必填', true); return; }
  if (dbList.some(conn => conn.name === name && (!editor.target || conn.name !== editor.target.name))) { toast('连接名已存在，请换一个名称。', true); return; }
  const renaming = !!(editor.target && name !== editor.target.name);
  if (renaming && !editor.target.revision) { toast('当前 Agent 不支持安全修改连接名，请先升级 Agent。', true); return; }
  const type = document.getElementById('db_type').value;
  if (myRole === 'developer' && type === 'sqlite') { toast('SQLite 本地文件连接仅限管理账号添加或修改', true); return; }
  const dbName = v('db_dbname');
  if (type === 'sqlite') {
    const err = !dbName ? '请填写 SQLite 数据库文件绝对路径'
      : /[?#]/.test(dbName) ? 'SQLite 文件路径不能包含 ? 或 # 参数字符'
      : /^(?:\\\\|\/\/)/.test(dbName) ? 'SQLite 文件路径不支持 UNC 网络共享路径，请填写本机绝对路径'
      : !((dbName.startsWith('/') && dbName.length > 1) || /^[A-Za-z]:[\\/].+/.test(dbName)) ? 'SQLite 文件路径必须为目标机器上的绝对路径'
      : /(?:^|[\\/])\.\.?(?:[\\/]|$)/.test(dbName) ? 'SQLite 文件路径不能包含相对路径段 . 或 ..'
      : /[\\/]$/.test(dbName) ? 'SQLite 文件路径不能以目录分隔符结尾' : '';
    if (err) {
      const msg = document.getElementById('dbConnectionMessage');
      if (msg) msg.textContent = err;
      toast(err, true);
      return;
    }
  }
  // 新建：总是按填的密码（空=无密码）；编辑：仅勾选"修改密码"时才改（SQLite 固定清空账号密码）
  const passSet = type === 'sqlite' ? true : (dbEditName ? !!(document.getElementById('db_passset') && document.getElementById('db_passset').checked) : true);
  const body = type === 'sqlite' ? {
    name, type,
    host: '', port: 0,
    user: '', password: '',
    password_set: passSet,
    db_name: dbName,
  } : {
    name, type,
    host: v('db_host'), port: parseInt(v('db_port'), 10) || 0,
    user: v('db_user'), password: document.getElementById('db_pass').value,
    password_set: passSet,
    db_name: dbName,
  };
  if (editor.target && editor.target.revision) body.revision = editor.target.revision;
  if (!editor.target) body.create_only = true;
  if (editor.target && !confirm(renaming ? `将 ${editor.target.label} 改名为 ${name} 并保存连接配置？` : `保存 ${editor.target.label} 的连接配置？`)) return;
  editor.busy = true;
  const form = document.getElementById('dbConnectionForm'); form.querySelectorAll('input,select,button').forEach(input => { input.disabled = true; });
  try {
    const endpoint = renaming ? editor.target.base + '/rename' : '/api/nodes/' + encodeURIComponent(editor.node) + '/db';
    await api('POST', endpoint, body);
    toast(renaming ? '连接已改名并保存' : editor.target ? '连接配置已保存' : '连接已添加');
    if (dbEditor === editor && selId === editor.node) { dbAddOpen = false; dbEditName = null; dbEditor = null; await loadDBs(); }
  } catch (e) { if (dbEditor === editor) document.getElementById('dbConnectionMessage').textContent = '保存失败：' + e.message; toast(e.message, true); }
  finally {
    editor.busy = false;
    if (dbEditor === editor && form.isConnected) {
      form.querySelectorAll('input,select,button').forEach(input => { input.disabled = false; });
      const passSet = document.getElementById('db_passset'); if (passSet) document.getElementById('db_pass').disabled = !passSet.checked;
    }
  }
}

async function removeDB(name) {
  const conn = dbFor === selId && dbList.find(item => item.name === name); if (!conn) return;
  const target = dbTarget(selId, conn);
  if (!dbWriteAllowed(target) || !dbTargetMatches(target)) return;
  if (!confirm(`删除数据库连接 ${target.label}？（只删面板里的连接配置，不动数据库本身）`)) return;
  dbWriteBusy.add(target.key);
  try {
    await api('DELETE', target.base + (target.revision ? '?expected=' + encodeURIComponent(target.revision) : ''));
    delete dbStatus[target.key];
    toast('已删除 ' + name);
    if (selId === target.node) await loadDBs();
  } catch (e) { toast(e.message, true); }
  finally { dbWriteBusy.delete(target.key); }
}
