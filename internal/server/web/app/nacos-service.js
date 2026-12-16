// ---- Nacos 服务：概览页与运行模式 ----
// The Agent reads the default MODE of the startup script before every start, so
// the mode is shown and changed through that file; older Agents work the same.
// Reads are audited: they happen when the drawer opens and after a change, not
// on the drawer's periodic refresh.
let nacosOverview = null;

function forgetNacosPage() { nacosOverview = null; }

const nacosModeLine = /^([ \t]*(?:export[ \t]+|set[ \t]+)?"?MODE[ \t]*=[ \t]*["']?)(cluster|standalone)(?=["'\s]|$)/im;

function nacosScriptMode(content) { const match = nacosModeLine.exec(content); return match ? match[2].toLowerCase() : ''; }
function nacosScriptWithMode(content, mode) { return content.replace(nacosModeLine, (_, head) => head + mode); }

function nacosProperty(content, name) {
  let value = '';
  for (const raw of String(content).split('\n')) {
    const line = raw.trim();
    if (!line || line[0] === '#' || line[0] === '!') continue;
    const at = line.indexOf('=');
    if (at > 0 && line.slice(0, at).trim() === name) value = line.slice(at + 1).trim();
  }
  return value;
}

async function loadNacosPage(node, service) {
  const key = JSON.stringify([node.id, service]);
  if (nacosOverview && nacosOverview.key === key) return;
  const page = nacosOverview = { key, loading: true };
  const base = `/api/nodes/${encodeURIComponent(node.id)}/services/${encodeURIComponent(service)}`;
  const read = async path => (await api('POST', `${base}/files/read`, { path, scope: '' })).content;
  const scripts = node.os === 'windows' ? ['bin/startup.cmd', 'bin/startup.sh'] : ['bin/startup.sh', 'bin/startup.cmd'];
  for (const path of scripts) {
    try { const content = await read(path); page.script = path; page.mode = nacosScriptMode(content); break; } catch (e) { page.error = page.error || e.message; }
  }
  try {
    const properties = await read('conf/application.properties');
    page.database = Number(nacosProperty(properties, 'db.num')) > 0 ? nacosProperty(properties, 'db.url.0') || '已配置' : '';
    page.auth = nacosProperty(properties, 'nacos.core.auth.enabled');
    page.console = nacosProperty(properties, 'nacos.console.port');
  } catch (e) { page.propertiesError = e.message; }
  if (node.nacos_database) {
    try { page.db = await api('POST', `${base}/nacos/database`, { op: 'get', db: { type: '' } }); page.database = page.db.db.type ? nacosDbSummary(page.db.db) : ''; }
    catch (e) { page.dbError = e.message; }
  }
  page.loading = false;
  if (nacosOverview === page && updSvc === service && updNodeId === node.id) renderUpd();
}

function nacosModeLabel(page) {
  return page.mode === 'standalone' ? '单机' : page.mode === 'cluster' ? '集群' : '无法识别';
}

function nacosOverviewHtml(svc, node) {
  if (!node.online) return '<div class="empty">机器离线，无法读取 Nacos 配置。</div>';
  loadNacosPage(node, svc.name);
  const page = nacosOverview;
  const manager = `<section class="form-sec"><h3>命名空间与配置</h3>
      <div class="d-note">使用 Nacos 自身账号登录后，管理命名空间与配置内容；发布配置后由 Nacos 通知订阅者。</div>
      <div style="margin-bottom:10px"><button type="button" onclick="openNacosManager(updSvc)" ${node.nacos_manage ? '' : 'disabled title="请先升级目标 Agent"'}>打开命名空间与配置管理</button></div></section>
    <div class="d-note">升级 Nacos 请用完整发行包部署新的独立实例，再迁移配置。</div>`;
  if (page.loading) return '<section class="form-sec"><h3>运行模式</h3><div class="d-note">正在读取运行模式…</div></section>' + manager;
  const operate = canServiceOperate(), database = page.database && !page.db ? page.database.replace(/\?.*$/, '') : page.database || '';
  const broken = page.mode === 'cluster' && !page.database && !page.propertiesError;
  const other = page.mode === 'cluster' ? 'standalone' : 'cluster';
  const fact = (label, value) => value ? `<span>${label}</span><div>${esc(value)}</div>` : '';
  return `<section class="form-sec"><h3>运行模式</h3>
      <div class="kv-grid">${page.script ? `<span>模式</span><div>${nacosModeLabel(page)} <span class="d-note">（${esc(page.script)} 的 MODE，每次启动时读取）</span></div>` : `<span>模式</span><div class="err-text">读取启动脚本失败：${esc(page.error || '')}</div>`}
        <span>数据库</span><div>${page.propertiesError ? `<span class="err-text">读取配置失败：${esc(page.propertiesError)}</span>` : database ? esc(database) : page.mode === 'standalone' ? '内置数据库（Derby）' : '未配置'}</div>
        ${fact('鉴权', page.auth === 'true' ? '已启用' : page.auth === 'false' ? '未启用' : '')}${fact('控制台端口', page.console)}${fact('安装目录', String(svc.jar || '').replace(/[\\/]target[\\/][^\\/]*$/, ''))}</div>
      ${page.db && (page.db.missing || []).length ? `<div class="notice-bad"><b>缺少${esc(page.db.missing.join('、'))}</b><div>在“数据库设置”里上传 JAR，重启后生效。</div></div>` : ''}
      ${broken ? `<div class="notice-bad"><b>当前配置无法启动</b><div>集群模式必须使用外部数据库，而 conf/application.properties 没有配置 db.num。官方安装包默认就是集群模式。单台使用请切换为单机；需要集群请先配置数据库和 conf/cluster.conf。</div></div>` : ''}
      ${operate && page.mode ? `<div class="responsive-toolbar" style="margin:10px 0">
        <button type="button" ${broken ? 'class="primary"' : ''} onclick="switchNacosMode('${other}')" ${page.busy ? 'disabled' : ''}>切换为${other === 'standalone' ? '单机' : '集群'}</button>
        ${node.nacos_database ? `<button type="button" onclick="openNacosDatabase()" ${page.db ? '' : `disabled title="${esc(page.dbError || '')}"`}>数据库设置</button>` : ''}
        <button type="button" onclick="editCfg('conf/application.properties','')">编辑 application.properties</button>
        ${page.mode === 'cluster' ? `<button type="button" onclick="editCfg('conf/cluster.conf','')">编辑 cluster.conf</button>` : ''}</div>` : '<div style="height:8px"></div>'}
    </section>${manager}`;
}

async function switchNacosMode(mode) {
  const page = nacosOverview, node = nodes.find(n => n.id === updNodeId), service = updSvc;
  if (!page || page.busy || !node || !canServiceOperate()) return;
  if (mode === 'cluster' && !page.database && !confirm('集群模式需要外部数据库，当前没有配置 db.num，切换后将无法启动。仍要切换？')) return;
  if (mode === 'standalone' && !confirm(`把 ${service} 切换为单机模式？\n\n修改 ${page.script} 的默认 MODE，下次启动或重启时生效。${page.database ? '仍使用已配置的外部数据库。' : '数据存在安装目录的内置数据库中。'}`)) return;
  const base = `/api/nodes/${encodeURIComponent(node.id)}/services/${encodeURIComponent(service)}`;
  page.busy = true; renderUpd();
  try {
    const { content } = await api('POST', `${base}/files/read`, { path: page.script, scope: '' });
    const next = nacosScriptWithMode(content, mode);
    if (nacosScriptMode(next) !== mode) throw new Error('启动脚本里没有可识别的 MODE');
    if (next !== content) await api('POST', `${base}/files/write`, { path: page.script, content: next, scope: '' });
    const current = updService(), running = serviceActive(current);
    forgetNacosPage();
    if (updSvc === service) renderUpd();
    if (!assignedRoleAction('service.control', canServiceOperate())) toast(`已切换为${mode === 'standalone' ? '单机' : '集群'}模式，${running ? '重启' : '启动'}后生效；当前账号没有启停服务的权限。`);
    else if (confirm(`已切换为${mode === 'standalone' ? '单机' : '集群'}模式。现在${running ? '重启' : '启动'} ${service}？`)) act(service, running ? 'restart' : 'start');
  } catch (e) { page.busy = false; toast('切换失败：' + e.message, true); if (nacosOverview === page) renderUpd(); }
}

// ---- Nacos 数据库 ----
// The same fields serve the deploy form (prefix nacos_) and the settings dialog
// (prefix nsvc_). Nacos itself only knows MySQL; other databases need a
// datasource plugin and a JDBC driver in plugins/.
const NACOS_DBS = {
  mysql: { name: 'MySQL', port: 3306, label: '数据库名', value: 'nacos', jars: '' },
  postgresql: { name: 'PostgreSQL', port: 5432, label: '数据库名', value: 'nacos', jars: 'Nacos 3.2.4 的安装包自带插件和驱动；旧版本要上传 PostgreSQL 数据源插件和 postgresql 驱动。' },
  oracle: { name: 'Oracle', port: 1521, label: '服务名', value: '', jars: '要上传 Oracle 驱动（ojdbc8.jar 或更新）；Nacos 3.2.4 自带数据源插件，旧版本还要上传插件。' },
  sqlserver: { name: 'SQL Server', port: 1433, label: '数据库名', value: 'nacos', jars: '要上传 nacos-plugin 项目的 SQL Server 数据源插件（含 ext-base，须与 Nacos 版本对应）和 mssql-jdbc 驱动。' },
  dm: { name: '达梦 DM8', port: 5236, label: '模式名', value: 'NACOS', jars: '只需上传达梦驱动 DmJdbcDriver18.jar（达梦安装目录 drivers/jdbc，或与 JDK 对应的版本）；数据源插件由 JarPilot 按 Nacos 版本自动生成。' },
};
let nacosDb = null;

function nacosDbSummary(db) {
  const place = db.url || `${db.host}:${db.port}${db.name ? '/' + db.name : ''}`;
  return `${(NACOS_DBS[db.type] || { name: db.type }).name} · ${place}${db.user ? ' · 账号 ' + db.user : ''}`;
}

function nacosDbFields(p, options = {}) {
  const db = options.db || { type: 'mysql' }, kind = NACOS_DBS[db.type] || NACOS_DBS.mysql;
  const value = (field, fallback) => esc(db[field] === undefined || db[field] === '' ? fallback : db[field]);
  return `<div class="form-grid">
      <div class="f-wide"><label for="${p}db_type">数据库类型</label><select id="${p}db_type" onchange="nacosDbTypeChanged('${p}')">${options.embedded ? `<option value="" ${db.type ? '' : 'selected'}>内置数据库（Derby）</option>` : ''}${Object.entries(NACOS_DBS).map(([type, item]) => `<option value="${type}" ${type === db.type ? 'selected' : ''}>${item.name}</option>`).join('')}</select></div>
    </div>
    <div id="${p}db_external" ${db.type ? '' : 'hidden'}><div class="form-grid">
      <div data-nacos-address><label for="${p}db_host">地址 *</label><input id="${p}db_host" value="${value('host', '')}" placeholder="192.168.1.10"></div>
      <div data-nacos-address><label for="${p}db_port">端口 *</label><input id="${p}db_port" type="number" min="1" max="65535" value="${value('port', kind.port)}"></div>
      <div data-nacos-address><label for="${p}db_name" id="${p}db_name_label">${kind.label}</label><input id="${p}db_name" value="${value('name', db.url ? '' : kind.value)}"></div>
      <div><label for="${p}db_user">账号 *</label><input id="${p}db_user" autocomplete="off" value="${value('user', '')}"></div>
      <div><label for="${p}db_password">密码</label><input id="${p}db_password" type="password" autocomplete="new-password" placeholder="${options.passwordSet ? '留空不修改' : ''}"></div>
      <div class="f-wide"><details class="sub-details" ${db.url ? 'open' : ''}><summary>直接填写 JDBC 地址（可选）</summary><input id="${p}db_url" style="width:100%" value="${value('url', '')}" placeholder="jdbc:…" spellcheck="false" oninput="nacosDbTypeChanged('${p}', true)"><div class="f-hint">填写后不再使用上面的地址、端口和库名。多个地址、Oracle SID 等写法用这里。</div></details></div>
      <div class="f-wide" id="${p}db_jars_wrap" ${kind.jars ? '' : 'hidden'}><label>插件和驱动 JAR</label>${fileBox(p + 'db_jars', '.jar', true, '可多选，放入 plugins 目录')}<div class="f-hint" id="${p}db_jars_hint">${kind.jars}</div></div>
    </div></div>`;
}

function nacosDbTypeChanged(p, urlOnly = false) {
  const type = v(p + 'db_type'), kind = NACOS_DBS[type], external = document.getElementById(p + 'db_external');
  external.hidden = !type;
  const custom = !!v(p + 'db_url');
  external.querySelectorAll('[data-nacos-address] input').forEach(input => { input.disabled = custom; });
  const result = document.getElementById(p + 'db_result'), upload = document.getElementById(p + 'db_upload');
  if (upload) upload.hidden = !kind || !kind.jars;
  if (!urlOnly && result) result.innerHTML = '';
  if (!kind || urlOnly) return;
  document.getElementById(p + 'db_port').value = kind.port;
  document.getElementById(p + 'db_name').value = kind.value;
  document.getElementById(p + 'db_url').value = '';
  external.querySelectorAll('[data-nacos-address] input').forEach(input => { input.disabled = false; });
  document.getElementById(p + 'db_name_label').textContent = kind.label + (type === 'dm' ? '' : ' *');
  document.getElementById(p + 'db_jars_wrap').hidden = !kind.jars;
  document.getElementById(p + 'db_jars_hint').textContent = kind.jars;
}

// Returns the filled database, or null after reporting what is missing.
function nacosDbRead(p) {
  const type = v(p + 'db_type'), kind = NACOS_DBS[type];
  if (!kind) return { type: '' };
  const db = { type, user: v(p + 'db_user'), password: document.getElementById(p + 'db_password').value }, url = v(p + 'db_url');
  if (url) {
    if (!/^jdbc:[a-z]+:/.test(url)) { toast('JDBC 地址应以 jdbc: 开头。', true); return null; }
    db.url = url;
  } else {
    db.host = v(p + 'db_host'); db.port = parseInt(v(p + 'db_port'), 10); db.name = v(p + 'db_name');
    if (!db.host || !Number.isInteger(db.port) || db.port < 1 || db.port > 65535 || !db.name && type !== 'dm') { toast(`请填写 ${kind.name} 的地址、端口和${kind.label}。`, true); return null; }
  }
  if (!db.user) { toast('请填写数据库账号。', true); return null; }
  return db;
}

function nacosDbJars(p) {
  const input = document.getElementById(p + 'db_jars'), files = input ? [...input.files] : [];
  if (files.some(file => !/^[\w.+-]+\.jar$/i.test(file.name))) { toast('插件和驱动只能是 .jar 文件，文件名不能含空格或中文。', true); return null; }
  return files;
}

function nacosDbResultHtml(result, settings = false) {
  const missing = (result.missing || []).length ? `<div class="warn-text">缺少${esc(result.missing.join('、'))}，Nacos 启动前要放入 plugins 目录。</div>` : '';
  if (!result.ok) return `<div class="err-text">连接失败：${esc(result.error || '未知原因')}</div>${missing}`;
  const script = result.script ? `建表脚本：${esc(result.script)}。` : '';
  const tables = result.tables === 'ready' ? '已有 Nacos 的表。'
    : result.tables === 'partial' ? `<span class="warn-text">只有部分 Nacos 的表，请核对是否选错了库。</span>`
    : `<span class="warn-text">还没有 Nacos 的表。</span>${script}${settings && result.script ? ' <button type="button" onclick="initNacosDatabase()">建表</button>' : ''}`;
  return `<div><span class="tag ok">连接成功</span> ${esc(result.version || '')}${result.latency_ms !== undefined ? ` · ${esc(result.latency_ms)} ms` : ''}${result.created ? ` · 已建 ${esc(result.created)} 张表` : ''}</div><div>${tables}</div>${missing}`;
}

async function testNacosDeployDatabase() {
  const nodeId = serviceDrawerNode, db = nacosDbRead('nacos_');
  if (!db || !serviceDrawerIs('nacos', nodeId)) return;
  const button = document.getElementById('nacosTestDatabaseBtn'), box = document.getElementById('nacos_db_result');
  button.disabled = true; box.innerHTML = '<div class="d-note">正在从目标机器连接…</div>';
  try { box.innerHTML = nacosDbResultHtml(await api('POST', `/api/nodes/${encodeURIComponent(nodeId)}/nacos/database`, { op: 'test', db })); }
  catch (e) { box.innerHTML = `<div class="err-text">测试失败：${esc(e.message)}</div>`; }
  finally { button.disabled = false; }
}

async function openNacosDatabase() {
  const node = nodes.find(n => n.id === updNodeId), service = updSvc, dialog = document.getElementById('nacosDatabaseDialog');
  if (!node || !node.online || !node.nacos_database || !canServiceOperate()) return;
  const state = nacosDb = { node: node.id, service, base: `/api/nodes/${encodeURIComponent(node.id)}/services/${encodeURIComponent(service)}`, info: null, busy: false };
  document.getElementById('nacosDatabaseTitle').textContent = `数据库设置 · ${service}`;
  document.getElementById('nacosDatabaseBody').innerHTML = '<div class="d-note">正在读取…</div>';
  if (!dialog.open) dialog.showModal();
  try { state.info = await nacosDbCall(state, { op: 'get', db: { type: '' } }); }
  catch (e) { if (nacosDb === state) document.getElementById('nacosDatabaseBody').innerHTML = `<div class="err-text">读取失败：${esc(e.message)}</div>`; return; }
  if (nacosDb === state) renderNacosDatabase();
}

function nacosDbCall(state, body) { return api('POST', `${state.base}/nacos/database`, body); }

function closeNacosDatabase() {
  if (nacosDb && nacosDb.busy) return;
  nacosDb = null;
  const dialog = document.getElementById('nacosDatabaseDialog'); if (dialog && dialog.open) dialog.close();
}

function renderNacosDatabase() {
  const { info } = nacosDb, body = document.getElementById('nacosDatabaseBody');
  if (info.read_only) { body.innerHTML = `<p>${esc(nacosDbSummary(info.db))}</p><div class="warn-text">${esc(info.read_only)}</div><div class="dialog-actions"><button type="button" onclick="closeNacosDatabase()">关闭</button></div>`; return; }
  body.innerHTML = `${nacosDbFields('nsvc_', { db: info.db, embedded: info.mode !== 'cluster' || !info.db.type, passwordSet: info.password_set })}
    <div class="responsive-toolbar"><button type="button" onclick="testNacosDatabase()">测试连接</button><button type="button" id="nsvc_db_upload" onclick="uploadNacosJars()">上传所选 JAR</button></div>
    <div id="nsvc_db_result" class="db-test-result" role="status">${(info.missing || []).length ? `<div class="warn-text">缺少${esc(info.missing.join('、'))}。</div>` : ''}</div>
    <div class="d-note">保存后写入 conf/application.properties，旧文件存为 .bak，重启后生效。<b>已有的命名空间、配置和用户不会迁移到新数据库</b>，切换前请先在 Nacos 控制台导出。${info.mode === 'cluster' ? '集群的每个节点都要改成同一个数据库。' : ''}</div>
    <div id="nacosDatabaseMessage" class="err-text" role="alert"></div>
    <div class="dialog-actions"><button type="button" onclick="closeNacosDatabase()">取消</button><button type="button" onclick="saveNacosDatabase(false)">保存</button>${assignedRoleAction('service.control', canServiceOperate()) ? '<button type="button" class="primary" onclick="saveNacosDatabase(true)">保存并重启</button>' : ''}</div>`;
  nacosDbTypeChanged('nsvc_', true);
}

// The stored password stays unless a new one is typed or the type changes.
function nacosDbFilled(state) {
  const db = nacosDbRead('nsvc_');
  if (db && db.type && !db.password && state.info.password_set && db.type === state.info.db.type) { delete db.password; db.keep_password = true; }
  return db;
}

async function nacosDbRun(work) {
  const state = nacosDb;
  if (!state || state.busy || !state.info) return;
  const body = document.getElementById('nacosDatabaseBody'), message = document.getElementById('nacosDatabaseMessage');
  state.busy = true; message.textContent = '';
  const controls = [...body.querySelectorAll('input,select,button')].filter(control => !control.disabled);
  controls.forEach(control => { control.disabled = true; });
  try { await work(state); }
  catch (e) { if (nacosDb === state) message.textContent = e.message; }
  finally { state.busy = false; controls.forEach(control => { control.disabled = false; }); }
}

function testNacosDatabase() {
  const state = nacosDb, db = state && state.info && nacosDbFilled(state);
  if (!db) return;
  if (!db.type) { toast('内置数据库不需要测试。'); return; }
  const box = document.getElementById('nsvc_db_result');
  box.innerHTML = '<div class="d-note">正在从目标机器连接…</div>';
  return nacosDbRun(async state => {
    try { box.innerHTML = nacosDbResultHtml(await nacosDbCall(state, { op: 'test', db, revision: state.info.revision }), true); }
    catch (e) { box.innerHTML = ''; throw e; }
  });
}

function initNacosDatabase() {
  const state = nacosDb, db = state && state.info && nacosDbFilled(state);
  if (!db || !db.type || !confirm(`在 ${nacosDbSummary(db)} 里创建 Nacos 的表？\n\n只在没有同名表时执行，不会删除或改动已有的表。`)) return;
  const box = document.getElementById('nsvc_db_result');
  return nacosDbRun(async state => { box.innerHTML = nacosDbResultHtml(await nacosDbCall(state, { op: 'init', db, revision: state.info.revision }), true); });
}

function uploadNacosJars() {
  const files = nacosDbJars('nsvc_');
  if (!files) return;
  if (!files.length) { toast('请先选择 JAR 文件。', true); return; }
  return nacosDbRun(async state => {
    try { for (const file of files) await pushFile(state.base, file, 'plugins/' + file.name); }
    finally { progHide(); }
    document.getElementById('nsvc_db_jars').value = ''; fileChanged('nsvc_db_jars', '可多选，放入 plugins 目录');
    document.getElementById('nsvc_db_result').innerHTML = `<div>已上传 ${files.map(file => esc(file.name)).join('、')}，重启后生效。</div>`;
  });
}

function saveNacosDatabase(restart) {
  const state = nacosDb, db = state && state.info && nacosDbFilled(state);
  if (!db) return;
  const before = state.info.db, changed = before.type !== db.type || before.host !== db.host || before.port !== db.port || before.name !== db.name || (before.url || '') !== (db.url || '');
  if (changed && !confirm(`把 ${state.service} 的数据库从 ${before.type ? nacosDbSummary(before) : '内置数据库'} 改为 ${db.type ? nacosDbSummary(db) : '内置数据库'}？\n\n已有的配置不会迁移。`)) return;
  return nacosDbRun(async state => {
    const body = { op: 'set', db, revision: state.info.revision };
    try { await nacosDbCall(state, body); }
    catch (e) {
      if (!/缺少.*plugins/.test(e.message) || !confirm(`${e.message}\n\n仍然保存？`)) throw e;
      await nacosDbCall(state, { ...body, force: true });
    }
    state.busy = false;
    const service = state.service, running = serviceActive(updSvc === service ? updService() : null);
    closeNacosDatabase(); forgetNacosPage(); toast('数据库设置已保存');
    if (updSvc === service && updNodeId === state.node) {
      renderUpd();
      if (restart) act(service, running ? 'restart' : 'start');
    }
  });
}
