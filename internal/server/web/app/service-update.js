// ---- 更新抽屉：jar 更新/回滚 + 配置文件上传/在线编辑 ----
let updSvc = null, updFiles = [], updBaks = [], editPath = null, updFileErr = null, updBakErr = null;
let updNodeId = null, updLoadTicket = 0;
let jarBatchMappings = [], jarUploadBusy = false;
let jarVerifyHealth = false;
let editingSpec = false, specCache = null;
let updWebIdx = 0, updWebFiles = [], updWebErr = null, editScope = '', webListOpen = false;
let remoteWebLinks = [], remoteWebEditorOpen = false, remoteWebDraft = { node: '', service: '', scope: 'web:0', path: '' };
let cfgEditTarget = null, cfgReadTicket = 0;
let updWebBackups = [], updWebBackupDir = '', updWebBackupErr = null, updWebMarkerErr = '';
let webUploadActive = null;
const webUploadSelections = { files: null, dir: null }, webUploadResults = new Map();
const webFileTrees = new Map();
const serviceFileTrees = new Map();
const backupDeleteBusy = new Set();
const backupNoteBusy = new Set();
const webRollbackBusy = new Set();
let editingProxy = false, proxyEditPath = null;

let updTimer = null;
let updTab = '';

async function openUpdate(name) {
  document.getElementById('u_jar').value = '';
  jarPickerTarget = null;
  jarBatchMappings = [];
  jarVerifyHealth = false;
  cfgReadTicket++; cfgEditTarget = null;
  updNodeId = selId;
  updSvc = name;
  forgetRedisPage(selId, name);
  forgetNacosPage();
  updTab = '';
  remoteWebLinks = [];
  remoteWebEditorOpen = false;
  editPath = null;
  editingSpec = false;
  editingProxy = false;
  webListOpen = false;
  updateUpdHead();
  openDrawer('updDrawer');
  document.getElementById('updBody').innerHTML = '<div class="empty">加载中…</div>';
  await loadRemoteWebLinks();
  await loadUpdData();
  // 每 10s 自动刷新列表；正在编辑时跳过，避免打扰
  if (updTimer) clearInterval(updTimer);
  updTimer = setInterval(() => {
    if (updSvc && editPath === null && !editingSpec &&
        document.getElementById('updDrawer').classList.contains('open') && !selectingIn(document.getElementById('updBody'))) {
      loadUpdData();
    }
  }, 10000);
}

let jarPickerTarget = null;
function pickUpdateJar() {
  if (jarUploadBusy || !updNodeId || !updSvc || !document.getElementById('updDrawer').classList.contains('open')) return;
  jarPickerTarget = { node: updNodeId, service: updSvc };
  document.getElementById('u_jar').click();
}
function jarBatchServices(nodeId) {
  const node = nodes.find(item => item.id === nodeId);
  return (node?.services || []).filter(service => service.jar && /\.jar$/i.test(service.jar) &&
    !service.frontend_only && !['nacos', 'redis', 'minio', 'rustfs'].includes(service.kind));
}
function jarMatchName(value) {
  return baseName(value).toLowerCase().replace(/\.jar$/, '')
    .replace(/[-_.]v?\d+(?:[._-]\d+)*(?:[-_.](?:snapshot|release|final))?$/, '');
}
function autoJarBatchMappings(files, services) {
  const mappings = files.map(file => {
    const raw = file.name.toLowerCase().replace(/\.jar$/, '');
    const stem = jarMatchName(file.name);
    const matches = services.map(service => {
      const names = [service.name, baseName(service.jar), service.label].filter(Boolean);
      const score = Math.max(0, ...names.map(name => {
        const candidate = String(name).toLowerCase().replace(/\.jar$/, '');
        return candidate === raw ? 3 : jarMatchName(candidate) === stem ? 2 : 0;
      }));
      return { name: service.name, score };
    });
    const best = Math.max(0, ...matches.map(match => match.score));
    const winners = matches.filter(match => best > 0 && match.score === best);
    return { service: winners.length === 1 ? winners[0].name : '', auto: winners.length === 1, targets: [], targetsOpen: false };
  });
  const counts = new Map();
  mappings.forEach(item => { if (item.service) counts.set(item.service, (counts.get(item.service) || 0) + 1); });
  mappings.forEach(item => { if (counts.get(item.service) > 1) { item.service = ''; item.auto = false; } });
  return mappings;
}
function setJarBatchMapping(index, service) {
  if (jarUploadBusy || !jarBatchMappings[index]) return;
  jarBatchMappings[index] = { service, auto: false, targets: [], targetsOpen: false };
  renderUpd();
}
function setJarBatchTargetsOpen(index, open) {
  if (jarBatchMappings[index]) jarBatchMappings[index].targetsOpen = open;
}
function setJarBatchTarget(index, nodeId, checked) {
  const mapping = jarBatchMappings[index];
  if (jarUploadBusy || !mapping) return;
  const targets = new Set(mapping.targets || []);
  if (checked) targets.add(nodeId);
  else targets.delete(nodeId);
  mapping.targets = [...targets];
  const summary = document.getElementById('jar_batch_targets_' + index);
  if (summary) summary.textContent = `同步部署到同组其它机器（已选 ${mapping.targets.length} 台）`;
}
function clearJarUploadFiles() {
  if (jarUploadBusy) return;
  jarBatchMappings = [];
  clearFile('u_jar', '选择一个或多个新版本 JAR');
  if (updSvc && document.getElementById('updDrawer').classList.contains('open')) renderUpd();
}
function jarBatchMappingHtml() {
  const files = Array.from(document.getElementById('u_jar').files);
  if (files.length < 2) return '';
  const services = jarBatchServices(updNodeId);
  return `<div class="jar-batch-map"><table><thead><tr><th>已选 JAR</th><th>对应服务</th></tr></thead><tbody>${files.map((file, index) => {
    const mapping = jarBatchMappings[index] || { service: '' };
    const others = nodes.filter(node => jarSyncTarget(node, updNodeId) &&
      (node.services || []).some(service => service.name === mapping.service));
    return `<tr><td><strong>${esc(file.name)}</strong><div class="d-note" style="padding:0;border:0">${fmtSize(file.size)}${mapping.auto ? ' · 已自动匹配' : ''}</div></td>
      <td><select class="jar-map-select" aria-label="${esc(file.name)} 对应服务" onchange="setJarBatchMapping(${index}, this.value)" ${jarUploadBusy ? 'disabled' : ''}>
        <option value="">请选择服务</option>${services.map(service => `<option value="${esc(service.name)}" ${mapping.service === service.name ? 'selected' : ''}>${esc(service.label || service.name)}${service.label ? ' · ' + esc(service.name) : ''}</option>`).join('')}</select></td></tr>
      ${mapping.service && others.length ? `<tr class="jar-batch-target-row"><td colspan="2"><details ${mapping.targetsOpen ? 'open' : ''} ontoggle="setJarBatchTargetsOpen(${index}, this.open)">
        <summary id="jar_batch_targets_${index}">同步部署到同组其它机器（已选 ${(mapping.targets || []).length} 台）</summary>
        <div class="jar-batch-target-list">${others.map(node => `<label><input type="checkbox" value="${esc(node.id)}" onchange="setJarBatchTarget(${index}, this.value, this.checked)" ${(mapping.targets || []).includes(node.id) ? 'checked' : ''} ${jarUploadBusy ? 'disabled' : ''}>${esc(node.label || node.name || node.id)}</label>`).join('')}</div>
      </details></td></tr>` : ''}`;
  }).join('')}</tbody></table><div class="d-note">每个 JAR 对应一个不同服务；无法确定的文件请手动选择。按列表顺序逐项更新，前一项失败则停止。</div></div>`;
}
function updateJarFileChanged() {
  if (!jarPickerTarget || jarPickerTarget.node !== updNodeId || jarPickerTarget.service !== updSvc || !document.getElementById('updDrawer').classList.contains('open')) {
    document.getElementById('u_jar').value = '';
    return;
  }
  const files = Array.from(document.getElementById('u_jar').files);
  jarBatchMappings = files.length > 1 ? autoJarBatchMappings(files, jarBatchServices(updNodeId)) : [];
  fileChanged('u_jar', '选择一个或多个新版本 JAR');
  renderUpd();
}

async function loadRemoteWebLinks() {
  const node = updNodeId, service = updSvc;
  if (!node || !service) return;
  try {
    const result = await api('GET', `/api/nodes/${encodeURIComponent(node)}/services/${encodeURIComponent(service)}/remote-web`);
    if (updNodeId === node && updSvc === service) remoteWebLinks = result.links || [];
  } catch (e) { if (updNodeId === node && updSvc === service) toast('读取跨机前端目录失败：' + e.message, true); }
}

function webEntries() {
  const local = (updSvcStatus().web_dirs || []).map((path, index) => ({ node: updNodeId, service: updSvc, scope: 'web:' + index, path, remote: false }));
  const remote = remoteWebLinks.map(link => {
    const node = nodes.find(item => item.id === link.target_node);
    const service = node && (node.services || []).find(item => item.name === link.target_service);
    const index = parseInt(String(link.scope || 'web:0').split(':')[1], 10) || 0;
    const path = service && (service.web_dirs || [])[index] || link.path;
    return { node: link.target_node, service: link.target_service, scope: link.scope, path, remote: true, linkId: link.id, managed: !!link.managed };
  });
  return local.concat(remote);
}

function updSvcStatus() {
  return ((nodes.find(x => x.id === selId) || {}).services || []).find(s => s.name === updSvc) || {};
}

async function loadUpdData() {
  const nodeId = updNodeId, service = updSvc;
  if (!nodeId || selId !== nodeId || !service) return;
  const node = nodes.find(n => n.id === nodeId);
  if (!node) return;
  const ticket = ++updLoadTicket, base = '/api/nodes/' + encodeURIComponent(nodeId) + '/services/' + encodeURIComponent(service);
  if ((node.services || []).some(s => s.name === service && s.kind === 'redis')) return loadRedisUpdData(nodeId, service, base, ticket);
  if ((node.services || []).some(s => s.name === service && s.kind === 'container')) return loadContainerUpdData(nodeId, service, base, ticket);
  const entries = webEntries();
  if (updWebIdx < 0 || updWebIdx >= entries.length) updWebIdx = 0;
  const index = updWebIdx, target = currentWebTarget();
  // Backups and files belong to the "文件与备份" menu; without it nothing is read.
  const files = roleMenuAllowed('files');
  const read = url => !files ? Promise.resolve({ data: {}, error: null }) : api('GET', url).then(data => ({ data: data || {}, error: null })).catch(e => ({ data: {}, error: e.message }));
  const [b, f, w, wb] = await Promise.all([
    read(`${base}/backups`),
    read(`${base}/files?tree=1`),
    target
      ? read(`${target.base}/files?scope=${encodeURIComponent(target.scope)}&tree=1`)
      : Promise.resolve({ data: {}, error: null }),
    target && (nodes.find(item => item.id === target.node) || {}).web_backups
      ? read(`${target.base}/webdir/backups?scope=${encodeURIComponent(target.scope)}`)
      : Promise.resolve({ data: {}, error: null }),
  ]);
  if (ticket !== updLoadTicket || selId !== nodeId || updNodeId !== nodeId || updSvc !== service || updWebIdx !== index || (currentWebTarget()?.key || '') !== (target?.key || '')) return;
  updBakErr = b.error; updFileErr = f.error; updWebErr = w.error; updWebBackupErr = wb.error;
  updBaks = b.data.backups || [];
  updFiles = f.data.files || [];
  acceptServiceFileTree({ node: nodeId, service, base, key: JSON.stringify([nodeId, service]) }, f.data, f.error);
  updWebFiles = w.data.files || [];
  const treeTarget = target;
  if (treeTarget) acceptWebTreeRoot(treeTarget, w.data, w.error);
  updWebBackups = (wb.data.backups || []).slice().sort((a, b) => String(b.mod_time || '').localeCompare(String(a.mod_time || ''))).slice(0, 5);
  updWebBackupDir = wb.data.path || '';
  updWebMarkerErr = wb.data.rollback_marker_error || '';
  renderUpd();
  const serviceTreeTarget = currentServiceFileTarget();
  if (serviceTreeTarget) refreshExpandedServiceTree(serviceTreeTarget);
  if (treeTarget && webListOpen) refreshExpandedWebTree(treeTarget);
}

function currentServiceFileTarget() {
  if (!updNodeId || !updSvc) return null;
  return { node: updNodeId, service: updSvc, base: '/api/nodes/' + encodeURIComponent(updNodeId) + '/services/' + encodeURIComponent(updSvc), key: JSON.stringify([updNodeId, updSvc]) };
}

function serviceFileTreeIsCurrent(target) {
  return !!(target && target.node === selId && target.node === updNodeId && target.service === updSvc && document.getElementById('updDrawer').classList.contains('open'));
}

function serviceFileTreeState(target) {
  if (!serviceFileTrees.has(target.key)) serviceFileTrees.set(target.key, { expanded: new Set(), dirs: new Map(), legacy: false, error: null, moveSource: '', moveDestination: '' });
  return serviceFileTrees.get(target.key);
}

function acceptServiceFileTree(target, data, error) {
  const state = serviceFileTreeState(target), root = treeDirectory(state, '');
  root.ticket++; root.busy = false; state.error = error;
  if (error) { root.error = error; return; }
  state.legacy = !data || data.tree !== true;
  if (!state.legacy) { treeAcceptPage(root, data, '', false); return; }
  state.dirs = new Map();
  const legacyRoot = treeDirectory(state, ''); legacyRoot.loaded = true;
  // Old Agents return only their known flat entries. Preserve their visibility
  // as a compatibility root while upgraded Agents use lazy directory reads.
  legacyRoot.entries = sortedWebTreeEntries((Array.isArray(data.files) ? data.files : [])
    .filter(file => file && typeof file.name === 'string')
    .map(file => ({ ...file, name: file.name.replace(/\\/g, '/') })));
}

const serviceFileTree = {
  state: serviceFileTreeState, current: serviceFileTreeIsCurrent, active: serviceFileTreeIsCurrent,
  render: target => renderServiceFileTree(target),
  query: (target, path, offset) => new URLSearchParams({ tree: '1', path, offset: String(offset) }),
  upgradeHint: 'Agent 未返回所请求目录，请升级 Agent 后重试。', clearRootError: true, skipLinks: true,
};

function loadServiceFileDirectory(target, path, more = false) { return loadTreeDirectory(serviceFileTree, target, path, more); }

function refreshExpandedServiceTree(target, path = '') { return refreshExpandedTree(serviceFileTree, target, path); }

function serviceFileTreeHtml(target) {
  const state = serviceFileTreeState(target), directory = treeDirectory(state, '');
  const node = nodes.find(item => item.id === target.node), service = (node?.services || []).find(item => item.name === target.service) || {};
  const jarName = String(service.jar || '').split(/[\\/]/).pop().toLowerCase();
  const manage = assignedRoleAction('service.file', canServiceOperate()), admin = canManage(), download = canDownloadServiceFiles(), viewLogs = roleMenuAllowed('logs');
  const fileManage = !!(nodes.find(node => node.id === target.node) || {}).file_manage;
  // Browsing, viewing and downloading only read; the rest changes files.
  const button = (action, path, text, extra = '') => `<button type="button" data-cfg-tree-key="${esc(target.key)}" data-cfg-tree-path="${esc(path)}" data-cfg-tree-action="${action}" data-role-action="${['toggle','more','retry','view','download'].includes(action) ? '' : 'service.file'}" onclick="serviceFileTreeAction(this)" ${extra}>${text}</button>`;
  const branch = (path, nested) => {
    const current = treeDirectory(state, path);
    let rows = current.entries.map(file => {
      const leaf = file.name.split('/').pop(), label = esc(leaf), expanded = state.expanded.has(file.name);
      if (file.is_dir && !file.is_link) return `<li role="treeitem" aria-expanded="${expanded}" style="margin:4px 0;list-style:none">
        ${button('toggle', file.name, (expanded ? '▾' : '▸') + ' 📁 ' + label, `aria-expanded="${expanded}" style="max-width:100%;white-space:normal;text-align:left;overflow-wrap:anywhere"`)}
        ${manage && fileManage ? button('mkdir', file.name, '新建子文件夹') : ''}${expanded ? branch(file.name, true) : ''}</li>`;
      const isJar = jarName && leaf.toLowerCase() === jarName;
      const canEdit = manage && !file.is_link && !file.is_dir && !isJar && !!file.editable;
      return `<li role="treeitem" style="display:flex;flex-wrap:wrap;align-items:center;gap:4px 8px;margin:5px 0;list-style:none">
        <span style="min-width:0;overflow-wrap:anywhere">${file.is_link ? '🔗' : '📄'} ${label}</span>
        <span style="font-size:11px;color:var(--muted)">${file.is_link ? '符号链接（不操作）' : fmtSize(Number(file.size) || 0)} ${esc(file.mod_time || '')}</span>
        ${canEdit ? `<button type="button" data-cfg-tree-key="${esc(target.key)}" data-cfg-tree-path="${esc(file.name)}" data-cfg-tree-action="edit" onclick="serviceFileTreeEdit(this)">编辑</button>` : ''}
        ${viewLogs ? button('view', file.name, '查看') : ''}
        ${download && node?.file_download && file.is_regular && !file.is_link ? button('download', file.name, '下载') : ''}
        ${manage && !file.is_link && !file.is_dir && !isJar ? button('rename', file.name, '重命名') + (fileManage ? button('move', file.name, '移动') : '') + button('delete', file.name, '删除', 'class="danger"') : ''}
      </li>`;
    }).join('');
    if (current.busy) rows += '<li role="none" style="list-style:none;color:var(--muted);margin:6px 0">正在读取目录…</li>';
    else if (!current.loaded && !current.error) rows += '<li role="none" style="list-style:none;color:var(--muted)">等待展开目录…</li>';
    else if (current.loaded && !current.entries.length && !current.error) rows += '<li role="none" style="list-style:none;color:var(--muted);margin:6px 0">空目录</li>';
    if (current.error) rows += `<li role="none" style="list-style:none;color:var(--bad);overflow-wrap:anywhere">读取失败：${esc(current.error)} ${button('retry', path, '重试', current.busy ? 'disabled' : '')}</li>`;
    if (current.limited) rows += `<li role="none" style="list-style:none;margin:6px 0">${button('more', path, '加载更多', current.busy ? 'disabled' : '')}<span class="d-note">已显示 ${current.entries.length} 项，每页最多 1000 项。</span></li>`;
    return `<ul role="${nested ? 'group' : 'tree'}" ${nested ? '' : 'aria-label="JAR 配置文件目录树"'} style="margin:0;padding-left:${nested ? '20px' : '0'};min-width:0">${rows}</ul>`;
  };
  const upgrade = state.legacy && admin && (nodes.find(node => node.id === target.node) || {}).preserve_upgrade
    ? `<button type="button" onclick="upgradeServiceFileAgent(${jsArg(target.node)})">升级 Agent</button>` : '';
  const destinations = new Set(['']);
  for (const directory of state.dirs.values()) for (const file of directory.entries) if (file.is_dir && !file.is_link) destinations.add(file.name);
  const movePicker = state.moveSource && manage && fileManage ? `<div class="d-note" style="margin:8px 0;padding:8px;border:1px solid var(--border);border-radius:6px">
    移动 ${esc(state.moveSource)} 到
    <select id="serviceFileMoveDestination" onchange="serviceFileTreeMoveSelect(this)">${[...destinations].sort().map(path => `<option value="${esc(path)}" ${path === state.moveDestination ? 'selected' : ''}>${path ? esc(path) : 'JAR 根目录'}</option>`).join('')}</select>
    <button type="button" onclick="confirmServiceFileMove()">确认移动</button>
    <button type="button" onclick="cancelServiceFileMove()">取消</button>
  </div>` : '';
  return (state.legacy ? `<div class="d-note" style="color:var(--warn)">旧 Agent 只返回已知的根目录文件，完整子目录浏览需要升级 Agent。${upgrade}</div>` : '') +
    (!fileManage && manage ? '<div class="d-note" style="color:var(--warn)">新建文件夹和移动文件需要升级 Agent。</div>' : '') +
    (download && node && !node.file_download ? '<div class="d-note" style="color:var(--warn)">文件下载需要更新该节点 Agent。</div>' : '') +
    (state.error ? `<div class="d-note" style="color:var(--bad)">读取文件列表失败：${esc(state.error)} ${button('retry', '', '重试')}</div>` : '') +
    movePicker + branch('', false);
}

function renderServiceFileTree(target) {
  const tree = document.getElementById('serviceFileTreeBody');
  if (!tree || !serviceFileTreeIsCurrent(target)) return;
  const active = tree.contains(document.activeElement) ? document.activeElement : null;
  const focus = active && { path: active.dataset.cfgTreePath, action: active.dataset.cfgTreeAction };
  tree.innerHTML = serviceFileTreeHtml(target);
  if (focus) {
    const next = [...tree.querySelectorAll('button')].find(item => item.dataset.cfgTreePath === focus.path && item.dataset.cfgTreeAction === focus.action);
    if (next) next.focus({ preventScroll: true });
  }
}

async function serviceFileTreeAction(button) {
  const target = currentServiceFileTarget();
  if (!serviceFileTreeIsCurrent(target) || target.key !== button.dataset.cfgTreeKey) { toast('目标已变化，请重新打开服务文件列表。', true); return; }
  const path = button.dataset.cfgTreePath || '', action = button.dataset.cfgTreeAction, state = serviceFileTreeState(target);
  if (action === 'toggle') {
    if (state.expanded.has(path)) state.expanded.delete(path);
    else state.expanded.add(path);
    renderServiceFileTree(target);
    if (state.expanded.has(path)) { await loadServiceFileDirectory(target, path); await refreshExpandedServiceTree(target, path); }
  } else if (action === 'more' || action === 'retry') {
    await loadServiceFileDirectory(target, path, action === 'more');
    await refreshExpandedServiceTree(target, path);
  } else if (action === 'view') openLogs(target.service, path);
  else if (action === 'download') {
    const file = [...state.dirs.values()].flatMap(directory => directory.entries).find(item => item.name === path);
    if (!canDownloadServiceFiles() || !nodes.find(item => item.id === target.node)?.file_download || !file?.is_regular || file.is_link) return;
    downloadTreeFile(`${target.base}/files/download?${new URLSearchParams({ path })}`, path);
  }
  else if (action === 'rename') await renameCfg(path, target);
  else if (action === 'mkdir') await createServiceFolder(path, target);
  else if (action === 'move') { state.moveSource = path; state.moveDestination = ''; renderServiceFileTree(target); }
  else if (action === 'delete') await delCfg(path, '', null);
}

function serviceFileTreeMoveSelect(select) {
  const target = currentServiceFileTarget();
  if (serviceFileTreeIsCurrent(target)) serviceFileTreeState(target).moveDestination = select.value;
}

function cancelServiceFileMove() {
  const target = currentServiceFileTarget();
  if (!serviceFileTreeIsCurrent(target)) return;
  serviceFileTreeState(target).moveSource = '';
  renderServiceFileTree(target);
}

async function confirmServiceFileMove() {
  const target = currentServiceFileTarget();
  if (!serviceFileTreeIsCurrent(target) || !canServiceOperate()) return;
  const state = serviceFileTreeState(target), source = state.moveSource, destination = state.moveDestination;
  if (!source) return;
  if ((source.split('/').slice(0, -1).join('/')) === destination) { toast('文件已在目标文件夹中', true); return; }
  try {
    await api('POST', `${target.base}/files/move`, { path: source, destination });
    refreshServiceTimes();
    if (!serviceFileTreeIsCurrent(target)) return;
    state.moveSource = '';
    toast(`已移动 ${source} 到 ${destination || 'JAR 根目录'}`);
    loadUpdData();
  } catch (e) { toast('移动失败: ' + e.message, true); }
}

async function createServiceFolder(parent, target) {
  if (!serviceFileTreeIsCurrent(target) || !canServiceOperate()) return;
  const raw = prompt(`在 ${parent || 'JAR 根目录'} 下新建文件夹：`);
  if (raw === null) return;
  const name = raw.trim();
  if (!name || name.includes('/') || name.includes('\\')) { toast('请输入单层文件夹名称', true); return; }
  if (!serviceFileTreeIsCurrent(target)) { toast('目标已变化，请重新打开服务文件列表。', true); return; }
  const path = parent ? parent + '/' + name : name;
  try {
    await api('POST', `${target.base}/files/mkdir`, { path });
    refreshServiceTimes();
    if (!serviceFileTreeIsCurrent(target)) return;
    if (parent) serviceFileTreeState(target).expanded.add(parent);
    toast(`已创建文件夹 ${path}`);
    loadUpdData();
  } catch (e) { toast('创建文件夹失败: ' + e.message, true); }
}

function serviceFileTreeEdit(button) {
  const target = currentServiceFileTarget();
  if (!serviceFileTreeIsCurrent(target) || target.key !== button.dataset.cfgTreeKey) { toast('目标已变化，请重新打开服务文件列表。', true); return; }
  editCfg(button.dataset.cfgTreePath);
}

function upgradeServiceFileAgent(nodeId) {
  if (nodeId !== selId || nodeId !== updNodeId || !updSvc || !document.getElementById('updDrawer').classList.contains('open')) return;
  pickAgentUp();
}

function agentTooOld(msg) {
  return msg && msg.indexOf('未知操作') >= 0
    ? `<div class="d-note" style="color:var(--bad)">该机器的 agent 版本过旧，不支持此功能——请更新目标机器上的 jarpilot-agent 后重试</div>`
    : `<div class="d-note" style="color:var(--bad)">读取失败: ${esc(msg)}</div>`;
}

function backupDeleteTarget(button) {
  const d = button.dataset;
  return { node: d.node, service: d.service, kind: d.kind, file: d.file, path: d.path || '', scope: d.scope || '', viewScope: d.viewScope, viewPath: d.viewPath || '',
    key: JSON.stringify([d.node, d.service, d.kind, d.scope || '', d.file, d.path || '']),
    base: '/api/nodes/' + encodeURIComponent(d.node) + '/services/' + encodeURIComponent(d.service) };
}

function backupDeleteIsCurrent(target) {
  if (target.kind === 'web') {
    const current = currentWebTarget();
    return !!(current && selId === updNodeId && target.node === current.node && target.service === current.service && target.scope === current.scope &&
      String(updWebIdx) === target.viewScope && target.viewPath === current.path && document.getElementById('updDrawer').classList.contains('open'));
  }
  return selId === updNodeId && target.node === updNodeId && target.service === updSvc && document.getElementById('updDrawer').classList.contains('open');
}

function backupDeleteUnavailable(target) {
  const node = nodes.find(n => n.id === target.node);
  return !canManageFilesAndBackups() ? '当前账号无权删除备份。'
    : !backupDeleteIsCurrent(target) ? '目标已变化，请重新打开目标服务的备份列表。'
    : !node || !node.online ? '节点已离线，请重新连接后删除备份。'
    : !node.backup_delete ? '请先升级 Agent，再使用删除备份功能。'
    : target.kind === 'web' && (webUploadActive || webRollbackBusy.size) ? '前端更新或回滚正在进行，请稍候。'
    : backupDeleteBusy.size ? '已有备份正在删除，请稍候。' : '';
}

function backupDeleteButton(kind, backup) {
  const web = kind === 'web' ? currentWebTarget() : null;
  const node = nodes.find(n => n.id === (web?.node || updNodeId));
  if (!canManageFilesAndBackups() || !node || !node.backup_delete) return '';
  const scope = web?.scope || '', viewPath = web?.path || '';
  const target = { node: web?.node || updNodeId, service: web?.service || updSvc, kind, file: backup.file, path: backup.path || '', scope, viewScope: String(updWebIdx), viewPath };
  target.key = JSON.stringify([target.node, target.service, kind, scope, target.file, target.path]);
  const reason = backupDeleteUnavailable(target);
  return `<button class="danger backup-delete-btn" data-node="${esc(target.node)}" data-service="${esc(target.service)}" data-kind="${kind}" data-file="${esc(target.file)}" data-path="${esc(target.path)}" data-scope="${esc(scope)}" data-view-scope="${updWebIdx}" data-view-path="${esc(viewPath)}" onclick="deleteBackup(this)" ${reason ? 'disabled' : ''} title="${esc(reason || '仅删除这份备份，不修改当前运行文件')}">${backupDeleteBusy.has(target.key) ? '正在删除…' : '删除备份'}</button>`;
}

function backupNoteCell(backup) {
  const note = backup.note || '';
  return `<span class="d-note" style="display:inline-block;max-width:220px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;vertical-align:middle" title="${esc(note)}">${note ? esc(note) : '未填写'}</span>`;
}

function backupNoteButton(kind, backup) {
  const web = kind === 'web' ? currentWebTarget() : null;
  const node = nodes.find(n => n.id === (web?.node || updNodeId));
  if (!canManageFilesAndBackups() || !node || !node.backup_notes) return '';
  const note = backup.note || '';
  const scope = web?.scope || '', viewPath = web?.path || '', targetNode = web?.node || updNodeId, targetService = web?.service || updSvc;
  const key = JSON.stringify([targetNode, targetService, kind, scope, backup.file, backup.path || '']);
  return `<button type="button" class="backup-note-btn" data-node="${esc(targetNode)}" data-service="${esc(targetService)}" data-kind="${kind}" data-file="${esc(backup.file)}" data-path="${esc(backup.path || '')}" data-scope="${esc(scope)}" data-view-scope="${updWebIdx}" data-view-path="${esc(viewPath)}" onclick="editBackupNote(this)" ${backupNoteBusy.has(key) ? 'disabled' : ''}>${note ? '修改备注' : '填写备注'}</button>`;
}

function backupMore(kind, backup) {
  const actions = [backupNoteButton(kind, backup), backupDeleteButton(kind, backup)].filter(Boolean).join(' ');
  const web = kind === 'web' ? currentWebTarget() : null;
  const key = JSON.stringify([web?.node || updNodeId, web?.service || updSvc, kind, kind === 'web' ? updWebIdx : '', backup.file, backup.path || '']);
  return actions ? `<details class="backup-more" data-key="${esc(key)}" ontoggle="positionBackupMore(this)"><summary>更多</summary><div class="backup-more-actions">${actions}</div></details>` : '';
}

function positionBackupMore(menu) {
  if (!menu.open) { menu.classList.remove('positioned'); return; }
  document.querySelectorAll('.backup-more[open]').forEach(other => { if (other !== menu) other.open = false; });
  const drawer = document.getElementById('updDrawer'), anchor = menu.querySelector('summary'), popup = menu.querySelector('.backup-more-actions');
  if (!drawer.classList.contains('open') || !anchor || !popup) { menu.open = false; return; }
  const host = drawer.getBoundingClientRect(), button = anchor.getBoundingClientRect();
  const width = popup.offsetWidth, height = popup.offsetHeight;
  const left = Math.max(8, Math.min(host.width - width - 8, button.right - host.left - width));
  const below = button.bottom - host.top + 5;
  popup.style.left = left + 'px';
  popup.style.top = (below + height <= host.height - 8 ? below : Math.max(8, button.top - host.top - height - 5)) + 'px';
  menu.classList.add('positioned');
}
document.addEventListener('scroll', () => { document.querySelectorAll('.backup-more[open]').forEach(positionBackupMore); }, true);
document.addEventListener('click', event => {
  const action = event.target.closest('.backup-more-actions button');
  if (action) { action.closest('.backup-more').open = false; return; }
  if (!event.target.closest('.backup-more')) document.querySelectorAll('.backup-more[open]').forEach(menu => { menu.open = false; });
});
document.addEventListener('keydown', event => {
  if (event.key !== 'Escape') return;
  const open = document.querySelector('.backup-more[open]');
  if (open) { event.preventDefault(); event.stopImmediatePropagation(); open.open = false; }
}, true);

async function editBackupNote(button) {
  const target = backupDeleteTarget(button), node = nodes.find(n => n.id === target.node);
  if (!canManageFilesAndBackups() || !node || !node.online || !node.backup_notes || !backupDeleteIsCurrent(target)) { toast('目标已变化或 Agent 尚不支持备份备注，请刷新后重试。', true); return; }
  const list = target.kind === 'web' ? updWebBackups : updBaks;
  const backup = list.find(item => item.file === target.file && (target.kind !== 'web' || item.path === target.path));
  if (!backup || backupNoteBusy.has(target.key)) { toast('备份列表已变化，请刷新后重试。', true); return; }
  const note = prompt('备份备注（可留空，最多 500 字；留空会清除备注）：', backup.note || '');
  if (note === null) return;
  if ([...note.trim()].length > 500) { toast('备份备注最多 500 字', true); return; }
  backupNoteBusy.add(target.key); button.disabled = true;
  try {
    const path = target.kind === 'web' ? '/webdir/backups/note' : '/backups/note';
    await api('POST', target.base + path, { scope: target.scope, file: target.file, expected_path: target.path, note });
    toast('备份备注已保存');
    if (backupDeleteIsCurrent(target)) await loadUpdData();
  } catch (e) { toast('保存备份备注失败：' + e.message, true); }
  finally { backupNoteBusy.delete(target.key); if (button.isConnected) button.disabled = false; }
}

function updateBackupDeleteButtons() {
  document.querySelectorAll('.backup-delete-btn').forEach(button => {
    const target = backupDeleteTarget(button), reason = backupDeleteUnavailable(target);
    button.disabled = !!reason;
    button.title = reason || '仅删除这份备份，不修改当前运行文件';
    button.textContent = backupDeleteBusy.has(target.key) ? '正在删除…' : '删除备份';
  });
}

function webRollbackUnavailable(target) {
  const node = nodes.find(n => n.id === target.node);
  return !canManageFilesAndBackups() ? '当前账号无权回滚前端目录。'
    : !backupDeleteIsCurrent(target) ? '目标已变化，请重新打开目标服务的前端备份列表。'
    : !node || !node.online ? '节点已离线，请重新连接后回滚。'
    : !node.web_rollback ? '请先升级 Agent，再使用前端回滚功能。'
    : webUploadActive || backupDeleteBusy.size || webRollbackBusy.size ? '前端更新、备份删除或回滚正在进行，请稍候。' : '';
}

function webRollbackButton(backup) {
  const web = currentWebTarget(), node = web && nodes.find(n => n.id === web.node);
  if (!canManageFilesAndBackups() || !node || !node.web_rollback) return '';
  const scope = web.scope, viewPath = web.path;
  const target = { node: web.node, service: web.service, kind: 'web', file: backup.file, path: backup.path || '', scope,
    viewScope: String(updWebIdx), viewPath, key: JSON.stringify([web.node, web.service, 'web', scope, backup.file, backup.path || '']) };
  const reason = webRollbackUnavailable(target);
  return `<button type="button" class="web-rollback-btn" data-node="${esc(target.node)}" data-service="${esc(target.service)}" data-kind="web" data-file="${esc(target.file)}" data-path="${esc(target.path)}" data-scope="${esc(scope)}" data-view-scope="${updWebIdx}" data-view-path="${esc(viewPath)}" onclick="rollbackWebBackup(this)" ${reason ? 'disabled' : ''} title="${esc(reason || '回滚整个前端目录；操作前自动备份当前内容')}">${webRollbackBusy.has(target.key) ? '正在回滚…' : '回滚'}</button>`;
}

function updateWebRollbackButtons() {
  document.querySelectorAll('.web-rollback-btn').forEach(button => {
    const target = backupDeleteTarget(button), reason = webRollbackUnavailable(target);
    button.disabled = !!reason;
    button.title = reason || '回滚整个前端目录；操作前自动备份当前内容';
    button.textContent = webRollbackBusy.has(target.key) ? '正在回滚…' : '回滚';
  });
}

async function rollbackWebBackup(button) {
  const target = backupDeleteTarget(button), reason = webRollbackUnavailable(target);
  if (reason) { toast(reason, true); return; }
  if (!updWebBackups.some(backup => backup.file === target.file && backup.path === target.path)) { toast('备份列表已变化，请刷新后重试。', true); return; }
  const node = nodes.find(n => n.id === target.node), label = (node.label || node.name || node.id) + ' / ' + target.service;
  if (!confirm(`将 ${label} 的整个前端目录回滚到此备份？\n${target.path}\n\n备份后新增的文件会被移除。操作前会先压缩备份当前目录；JAR 服务不会自动重启。`)) return;
  webRollbackBusy.add(target.key); updateWebRollbackButtons(); updateBackupDeleteButtons();
  try {
    const result = await api('POST', target.base + '/webdir/rollback', { scope: target.scope, file: target.file, expected_path: target.path });
    toast(`${label}：前端目录已回滚到 ${target.file}` + (result.before_backup ? '\n回滚前版本已备份：' + result.before_backup.file : '') + (result.warning ? '\n' + result.warning : ''));
    refreshServiceTimes();
    if (backupDeleteIsCurrent(target)) await loadUpdData();
  } catch (e) { toast(`${label}：前端回滚失败：${e.message}`, true); }
  finally { webRollbackBusy.delete(target.key); updateWebRollbackButtons(); updateBackupDeleteButtons(); }
}

function backupDeleteSupportHtml(kind = 'jar') {
  const web = kind === 'web' ? currentWebTarget() : null;
  const node = nodes.find(n => n.id === (web?.node || updNodeId));
  if (!canManageFilesAndBackups() || !node || node.backup_delete) return '';
  return `<div class="d-note">该 Agent 尚不支持删除备份，请先升级 Agent。
    ${canManage() && !web?.remote && node.online && node.preserve_upgrade ? '<button class="backup-delete-upgrade" onclick="upgradeBackupAgent()">升级 Agent</button>' : web?.remote ? '请到目标机器节点页升级。' : !node.preserve_upgrade ? '旧版 Agent 请安排维护后升级。' : ''}</div>`;
}

function upgradeBackupAgent() {
  if (updNodeId !== selId || !updSvc || !document.getElementById('updDrawer').classList.contains('open')) { toast('目标已变化，请重新打开目标服务后升级 Agent。', true); return; }
  pickAgentUp();
}

async function deleteBackup(button) {
  const target = backupDeleteTarget(button), reason = backupDeleteUnavailable(target);
  if (reason) { toast(reason, true); return; }
  const list = target.kind === 'web' ? updWebBackups : updBaks;
  if (!list.some(backup => backup.file === target.file && (target.kind !== 'web' || backup.path === target.path))) { toast('备份列表已变化，请刷新后重试。', true); return; }
  const node = nodes.find(n => n.id === target.node), label = (node.label || node.name || node.id) + ' / ' + target.service;
  if (!confirm(`确认删除 ${label} 的${target.kind === 'web' ? '前端 ZIP' : 'JAR'}备份？\n${target.path || target.file}\n删除后不能使用该备份恢复。当前运行文件不变。`)) return;
  backupDeleteBusy.add(target.key); updateBackupDeleteButtons(); updateWebRollbackButtons();
  try {
    const body = target.kind === 'web' ? { scope: target.scope, file: target.file, expected_path: target.path } : { file: target.file };
    await api('POST', target.base + (target.kind === 'web' ? '/webdir/backups/delete' : '/backups/delete'), body);
    toast(`${label}：备份已删除（${target.file}）`);
    if (backupDeleteIsCurrent(target)) await loadUpdData();
  } catch (e) { toast(`${label}：删除备份失败：${e.message}`, true); }
  finally { backupDeleteBusy.delete(target.key); updateBackupDeleteButtons(); updateWebRollbackButtons(); }
}

function renderUpd() {
  if (editPath !== null || editingSpec || editingProxy) return;
  // 文件 input 固定在抽屉外层，不会在打开系统文件选择器期间被自动刷新替换。
  const savedTargets = [...document.querySelectorAll('.jt:checked')].map(x => x.value);
  const openBackupMenus = new Set([...document.querySelectorAll('.backup-more[open]')].map(menu => menu.dataset.key));
  const selectedNode = nodes.find(x => x.id === selId) || {};
  const svc = (selectedNode.services || []).find(s => s.name === updSvc) || {};
  if (svc.kind === 'redis') { updateUpdHead(); renderRedisUpd(svc, selectedNode); return; }
  if (svc.kind === 'container') { updateUpdHead(); renderContainerUpd(svc, selectedNode); return; }
  const bakRows = updBaks.map(b => `<tr>
      <td>${esc(b.mod_time)}</td><td>${fmtSize(b.size)}</td><td>${backupNoteCell(b)}</td>
      <td><button onclick="doRollback(${jsArg(b.file)})">回滚</button> ${backupMore('jar', b)}</td>
    </tr>`).join('');
  updateUpdHead();
  const serviceTreeTarget = currentServiceFileTarget();
  const jarPanel = `<section class="form-sec"><h3>更新 JAR</h3>
      <div class="d-note">${esc(svc.jar || '未配置 JAR 路径')}</div>
      <div class="filebox" onclick="pickUpdateJar()"><span class="fb-btn">选择 JAR</span>
        <span class="fb-text" id="u_jar_text">选择一个或多个新版本 JAR</span>
        <span class="fb-clear" id="u_jar_clear" style="display:none" onclick="event.stopPropagation();clearJarUploadFiles()" title="清除">✕</span></div>
      ${jarBatchMappingHtml()}
      ${jarTargetsHtml()}
      <label class="check-line" style="margin:10px 0 2px"><input id="jarVerifyHealth" type="checkbox" style="width:auto" onchange="jarVerifyHealth=this.checked" ${jarVerifyHealth ? 'checked' : ''}>等待健康验收，失败自动回滚</label>
      <div class="d-note">不勾选时，重启指令下发后即完成，健康状态稍后在服务列表查看。旧 Agent 仍按原方式验收。</div>
      <div style="margin:8px 0 10px"><button class="primary" onclick="deployJar()" ${jarUploadBusy ? 'disabled' : ''}>${document.getElementById('u_jar').files.length > 1 ? '按对应关系批量更新' : '上传并重启'}</button></div></section>
    ${roleMenuAllowed('files') ? `<section class="form-sec"><h3>历史版本</h3>
      ${backupDeleteSupportHtml()}
      ${updBakErr ? agentTooOld(updBakErr) : (bakRows
        ? `<div class="table-scroll"><table id="jarBackupTable"><thead><tr><th>备份时间</th><th>大小</th><th>备注</th><th>操作</th></tr></thead><tbody>${bakRows}</tbody></table></div>`
        : '<div class="d-note">暂无备份，通过这里更新 JAR 后自动产生。</div>')}</section>` : ''}`;
  const filesPanel = `<div class="responsive-toolbar" style="margin-bottom:8px"><button onclick="pickFiles()">上传文件</button>
      ${canServiceOperate() && selectedNode.file_manage ? `<button type="button" onclick="createServiceFolder('', currentServiceFileTarget())">新建文件夹</button>` : ''}
      <span class="d-note" style="display:inline;margin:0">同名旧文件自动存 .bak；修改后通常需要重启生效</span></div>
    ${updFileErr ? agentTooOld(updFileErr) : serviceTreeTarget ? `<div id="serviceFileTreeBody">${serviceFileTreeHtml(serviceTreeTarget)}</div>` : '<div class="d-note">当前服务目标不可用</div>'}`;
  const panels = { deploy: jarPanel, files: filesPanel, web: webSectionHtml(svc), proxy: proxySectionHtml(),
    overview: svc.kind === 'nacos' ? nacosOverviewHtml(svc, selectedNode) : binaryOverviewHtml(svc) };
  document.getElementById('updBody').innerHTML = updTabsHtml(svc, selectedNode, panels);
  if (document.getElementById('u_jar').files.length && document.getElementById('u_jar_text')) fileChanged('u_jar', '选择一个或多个新版本 JAR');
  for (const id of savedTargets) {
    const cb = document.querySelector(`.jt[value="${id}"]`);
    if (cb) cb.checked = true;
  }
  document.querySelectorAll('.backup-more').forEach(menu => { if (openBackupMenus.has(menu.dataset.key)) menu.open = true; });
}

// ---- 抽屉头、状态条与分页签 ----
function updService() { return ((nodes.find(n => n.id === updNodeId) || {}).services || []).find(s => s.name === updSvc) || {}; }
function serviceDeploysJar(svc) { return !svc.frontend_only && !['nacos', 'redis', 'minio', 'rustfs', 'tomcat'].includes(svc.kind) && (!!svc.jar || !svc.kind); }

// Only actions that apply to this service are offered.
function updateUpdHead() {
  const svc = updService(), node = nodes.find(n => n.id === updNodeId) || {};
  document.getElementById('updTitle').textContent = `${svc.label || updSvc} · ${node.label || node.name || ''}`;
  document.getElementById('updTitle').title = `${updSvc} · ${node.label || node.name || ''}`;
  document.getElementById('updReleaseBtn').hidden = !serviceDeploysJar(svc);
  document.getElementById('updCompareBtn').hidden = !nodes.some(n => n.id !== updNodeId && (n.services || []).some(s => s.name === updSvc));
  document.getElementById('updRestartBtn').hidden = !!svc.frontend_only || !canServiceOperate();
}

// Quietly re-reads the node list so the service list's last-update times
// follow a file change made from the drawer.
function refreshServiceTimes() {
  refresh(false, true).catch(() => {});
}

function serviceStripUpdatedFacts(svc) {
  const backendAt = validUpdatedAt(svc.backend_updated_at), frontendAt = validUpdatedAt(svc.frontend_updated_at);
  return [backendAt ? '后端更新 ' + fmtUpdatedShort(backendAt) : '',
    frontendAt ? '前端更新 ' + fmtUpdatedShort(frontendAt) : ''].filter(Boolean);
}

function serviceStripHtml(svc) {
  const updated = serviceStripUpdatedFacts(svc);
  if (svc.frontend_only) return `<div class="svc-strip"><div class="svc-strip-facts"><span class="tag stopped">前端站点</span><span>只管理静态文件与备份，不启动进程</span>${updated.map(text => `<span>${esc(text)}</span>`).join('')}</div></div>`;
  const health = svc.healthy === undefined || svc.healthy === null ? '' : svc.healthy ? '<span class="tag ok">健康</span>' : '<span class="tag FAIL">不健康</span>';
  const facts = [svc.name !== (svc.label || svc.name) ? svc.name : '', svc.pid ? 'PID ' + svc.pid : '', svc.mem_rss ? '内存 ' + fmtGB(svc.mem_rss) : '', svc.uptime_sec ? '已运行 ' + fmtUptime(svc.uptime_sec) : '', svc.restarts ? `自动重启 ${svc.restarts} 次` : '', svc.health_target ? '健康检查 ' + svc.health_target : '', ...updated].filter(Boolean);
  const failing = (svc.state === 'failed' || svc.state === 'backoff') && svc.last_error;
  return `<div class="svc-strip"><div class="svc-strip-facts"><span class="tag ${esc(svc.state)}">${esc(serviceStateName(svc.state))}</span>${health}${facts.map(text => `<span>${esc(text)}</span>`).join('')}</div>
    <div class="svc-strip-actions">${canServiceOperate() ? `${serviceActive(svc) ? `<button onclick="act(${jsArg(svc.name)},'stop')">停止</button>` : `<button onclick="act(${jsArg(svc.name)},'start')">启动</button>`}` : ''}
      <button onclick="openLogs(updSvc)">日志</button>${svc.kind === 'redis' ? '' : '<button onclick="editSpec()">编辑配置</button>'}${canRemoveService() ? `<button class="danger" onclick="removeSvc(updSvc)">删除</button>` : ''}</div>
    ${failing ? `<div class="svc-strip-error">${esc(svc.last_error)}</div>` : ''}</div>`;
}

function updTabList(svc) {
  const list = [];
  if (svc.kind === 'nacos' || ['minio', 'rustfs', 'redis', 'container'].includes(svc.kind)) list.push(['overview', '概览']);
  if (svc.kind === 'container') list.push(['image', '镜像']);
  if (serviceDeploysJar(svc)) list.push(['deploy', '更新发布']);
  const web = ['web', svc.kind === 'tomcat' ? '前端与 WAR' : '前端'];
  if (svc.frontend_only || svc.kind === 'tomcat') list.push(web);
  if (!svc.frontend_only) list.push(['files', ['nacos', 'minio', 'rustfs', 'redis', 'tomcat', 'container'].includes(svc.kind) ? '文件' : '配置文件']);
  if (serviceDeploysJar(svc) || ['minio', 'rustfs'].includes(svc.kind) && (svc.web_dirs || []).length) list.push(web);
  if (!['redis', 'nacos', 'minio', 'rustfs'].includes(svc.kind) && ngRowData && !ngRowData.error && (ngRowData.configured || ngRowData.conf_ok)) list.push(['proxy', '反向代理']);
  // Files and front-end directories are read through the "文件与备份" menu.
  return roleMenuAllowed('files') ? list : list.filter(([key]) => key !== 'files' && key !== 'web');
}

function updTabsHtml(svc, node, panels) {
  const tabs = updTabList(svc), current = (tabs.find(([key]) => key === updTab) || tabs[0] || [''])[0];
  return serviceStripHtml(svc) + (tabs.length > 1 ? `<div id="updTabs" class="page-tabs" role="tablist" aria-label="服务管理">${tabs.map(([key, label]) =>
    `<button type="button" role="tab" data-upd-tab="${key}" aria-selected="${key === current}" onclick="setUpdTab('${key}')">${label}</button>`).join('')}</div>` : '')
    + tabs.map(([key]) => `<div data-upd-panel="${key}" role="tabpanel" ${key === current ? '' : 'hidden'}>${panels[key] || ''}</div>`).join('');
}

function setUpdTab(key) {
  updTab = key;
  document.querySelectorAll('#updBody [data-upd-tab]').forEach(tab => tab.setAttribute('aria-selected', String(tab.dataset.updTab === key)));
  document.querySelectorAll('#updBody [data-upd-panel]').forEach(panel => { panel.hidden = panel.dataset.updPanel !== key; });
  if (key === 'image') loadContainerImages();
}

function binaryOverviewHtml(svc) {
  const reset = svc.kind === 'rustfs' && assignedRoleAction('service.edit', canServiceOperate())
    ? `<section class="form-sec"><h3>管理员密码</h3><div id="rfsAdmin">${rustfsPasswordIntro()}</div></section>` : '';
  return `<section class="form-sec"><h3>${svc.kind === 'minio' ? 'MinIO' : 'RustFS'}</h3>
    <div class="d-note">由 Agent 直接监管前台进程，数据存放在独立目录。配置文件在“文件”里查看；更新程序请部署新的独立实例并迁移数据。</div></section>` + reset;
}

// ---- RustFS 管理员密码 ----
// RustFS reads its administrator from --access-key / --secret-key, or from
// RUSTFS_ACCESS_KEY / RUSTFS_SECRET_KEY; the option wins over the variable.
// Its stored data is not tied to the password (IAM data is protected by the
// separate RUSTFS_IAM_MASTER_KEY), so a new password takes effect on restart.
function rustfsPasswordIntro() {
  return `<button type="button" onclick="rustfsPasswordForm()">重置管理员密码</button>
    <div class="f-hint">忘记密码或需要更换时使用：改的是这个服务启动时的 RUSTFS_SECRET_KEY，重启 RustFS 后生效，数据不受影响。</div>`;
}

function rustfsOption(exec, name) {
  for (let i = 0; i < exec.length; i++) {
    if (exec[i] === name && i + 1 < exec.length) return { index: i, count: 2, value: exec[i + 1] };
    if (exec[i].startsWith(name + '=')) return { index: i, count: 1, value: exec[i].slice(name.length + 1) };
  }
  return null;
}

// rustfsWithPassword returns the service definition starting RustFS with
// the new password. A password given on the command line is moved into the
// environment, where the operation record hides it.
function rustfsWithPassword(spec, password) {
  const next = JSON.parse(JSON.stringify(spec));
  next.exec = [...(next.exec || [])];
  next.env = { ...(next.env || {}) };
  const file = rustfsOption(next.exec, '--secret-key-file');
  if (file || next.env.RUSTFS_SECRET_KEY_FILE) throw new Error(`这个 RustFS 的密码读自文件 ${file ? file.value : next.env.RUSTFS_SECRET_KEY_FILE}，请在机器上修改那个文件后重启 RustFS`);
  const option = rustfsOption(next.exec, '--secret-key');
  if (option) next.exec.splice(option.index, option.count);
  next.env.RUSTFS_SECRET_KEY = password;
  return next;
}

function rustfsGeneratePassword() {
  const letters = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789', bytes = new Uint8Array(24);
  crypto.getRandomValues(bytes);
  const input = document.getElementById('rfs_pw');
  if (input) { input.value = [...bytes].map(b => letters[b % letters.length]).join(''); input.type = 'text'; }
}

let rustfsTarget = null;
async function rustfsPasswordForm() {
  const box = document.getElementById('rfsAdmin');
  if (!box || !updNodeId || !updSvc) return;
  const target = rustfsTarget = { node: updNodeId, service: updSvc };
  box.textContent = '读取当前配置…';
  let spec;
  try { spec = (await api('GET', `/api/nodes/${encodeURIComponent(target.node)}/services/${encodeURIComponent(target.service)}`)).spec; }
  catch (e) { if (rustfsTarget === target) box.innerHTML = rustfsPasswordIntro(); toast('读取 RustFS 配置失败：' + e.message, true); return; }
  if (rustfsTarget !== target || document.getElementById('rfsAdmin') !== box) return;
  const option = rustfsOption(spec.exec || [], '--access-key'), user = option ? option.value : (spec.env || {}).RUSTFS_ACCESS_KEY;
  const svc = ((nodes.find(n => n.id === target.node) || {}).services || []).find(item => item.name === target.service) || {};
  const running = svc.state === 'running', control = assignedRoleAction('service.control', canServiceOperate());
  box.innerHTML = `<div class="form-grid">
      <div class="f-wide"><label>管理员账号</label><div>${user ? `<code>${esc(user)}</code>（不变）` : '服务配置里没有设置，使用机器环境变量里的 RUSTFS_ACCESS_KEY 或 RustFS 的默认账号（不变）'}</div></div>
      <div class="f-wide"><label for="rfs_pw">新密码 *</label><div class="f-inline"><input id="rfs_pw" type="password" autocomplete="new-password" style="flex:1"><button type="button" onclick="rustfsGeneratePassword()">随机生成</button></div><div class="f-hint">12–128 位，不能含换行（与部署时的要求相同）</div></div>
      <div class="chk f-wide"><input type="checkbox" id="rfs_restart" ${running && control ? 'checked' : ''} ${control ? '' : 'disabled'}><label for="rfs_restart">保存后立即重启 RustFS，让新密码生效${control ? '' : '（当前账号没有“启动、停止、重启服务”权限，请让有权限的人重启）'}</label></div>
    </div>
    <div class="d-note">用旧密码连接的程序（应用、mc 等客户端）要改成新密码；已签发的临时凭证会失效。</div>
    <div class="form-actions"><button type="button" onclick="rustfsPasswordCancel()">取消</button><button type="button" class="primary" onclick="saveRustfsPassword()">保存新密码</button></div>`;
}

function rustfsPasswordCancel() {
  rustfsTarget = null;
  const box = document.getElementById('rfsAdmin');
  if (box) box.innerHTML = rustfsPasswordIntro();
}

async function saveRustfsPassword() {
  const box = document.getElementById('rfsAdmin'), target = rustfsTarget;
  if (!box || !target) return;
  const password = document.getElementById('rfs_pw').value, restart = document.getElementById('rfs_restart').checked;
  // The rule the Agent applies when deploying RustFS.
  if (password.length < 12 || password.length > 128 || /[\r\n\0]/.test(password)) { toast('密码须为 12–128 位，不能含换行。', true); return; }
  const base = `/api/nodes/${encodeURIComponent(target.node)}/services/${encodeURIComponent(target.service)}`;
  box.querySelectorAll('button, input').forEach(element => { element.disabled = true; });
  let restarted = false, restartError = '';
  try {
    const spec = (await api('GET', base)).spec;
    await api('PUT', base, rustfsWithPassword(spec, password));
    if (restart) {
      try { await api('POST', base + '/restart'); restarted = true; } catch (e) { restartError = e.message; }
    }
  } catch (e) {
    toast('重置密码失败：' + e.message, true);
    if (rustfsTarget === target && document.getElementById('rfsAdmin') === box) box.querySelectorAll('button, input').forEach(element => { element.disabled = false; });
    return;
  }
  rustfsTarget = null;
  refresh();
  const state = restarted ? 'RustFS 已重启，新密码已生效。' : restartError ? `但重启失败：${restartError}。重启 RustFS 后新密码才生效。` : '重启 RustFS 后生效。';
  toast('新密码已保存，' + state, !!restartError);
  if (document.getElementById('rfsAdmin') !== box) return;
  box.innerHTML = `<div class="d-note">新密码已保存，${esc(state)}这里只显示这一次，请记下：</div>
    <div class="f-inline"><code id="rfs_new_pw">${esc(password)}</code><button type="button" onclick="copyText(document.getElementById('rfs_new_pw').textContent).then(ok => toast(ok ? '已复制' : '复制失败，请手动选中复制', !ok))">复制</button></div>
    <div class="form-actions"><button type="button" onclick="rustfsPasswordCancel()">完成</button></div>`;
}

// 同一分组里其它在线机器上有同名服务的，可勾选一起部署
function jarTargetsHtml() {
  if (document.getElementById('u_jar').files.length > 1) return '';
  const others = nodes.filter(n => jarSyncTarget(n, selId) &&
    (n.services || []).some(s => s.name === updSvc));
  if (!others.length) return '';
  const group = nodeGroupLabel((nodes.find(n => n.id === selId) || {}).group_id);
  return `<div style="margin-top:8px">
    <span class="d-note" style="display:inline" title="只能同时部署到同一分组的机器">同时部署到同一分组${group ? `（${esc(group)}）` : ''}其它机器的同名服务：</span>
    ${others.map(n => `<label style="font-size:12.5px;margin-right:12px;cursor:pointer">
      <input type="checkbox" class="jt" value="${esc(n.id)}"> ${esc(n.label || n.name)}</label>`).join('')}
  </div>`;
}

// 反向代理快捷区：直接在更新抽屉里改代理规则并检测/重载
function proxySectionHtml() {
  if (!ngRowData || ngRowData.error) return '';
  const okCfg = ngRowData.configured || ngRowData.conf_ok;
  const cfg = ngRowData.config || {};
  if (!okCfg) return '';
  return `
    <section class="form-sec"><h3>反向代理（${esc(cfg.type || 'nginx')}）</h3>
    <div style="padding-bottom:10px">
      <button class="primary" onclick="editProxyCfg()">编辑配置文件（${esc(proxyMainFile())}）</button>
      <button onclick="ngQuick('test')">检测</button>
      <button onclick="ngQuickReload()">重载</button>
      <button onclick="openNginx()">完整管理</button>
      <div class="d-note" style="margin:8px 0 0">给本服务加或改代理规则后，先“检测”通过再“重载”生效。</div>
    </div></section>`;
}

function proxyMainFile() {
  const cfg = (ngRowData && ngRowData.config) || {};
  if (cfg.type === 'crest') return baseName(cfg.conf_file || 'crest.yml');
  return 'nginx.conf';
}

async function editProxyCfg() {
  const path = proxyMainFile();
  try {
    const d = await api('POST', `${nodeBase()}/nginx/read`, { path });
    editingProxy = true;
    proxyEditPath = path;
    document.getElementById('updBody').innerHTML = `
      <div class="responsive-toolbar" style="justify-content:space-between;margin-bottom:8px">
        <strong style="font-size:13px">反向代理配置 - ${esc(path)}</strong>
        <span>
          <button class="primary" onclick="saveProxyCfg()">保存</button>
          <button onclick="ngQuick('test')">检测</button>
          <button onclick="ngQuickReload()">重载</button>
          <button onclick="editingProxy=false;renderUpd()">返回</button>
        </span>
      </div>
      <div id="pxEd"></div>
      <div class="d-note" style="margin-top:6px">保存后旧文件自动 .bak；生效流程：保存 → 检测 → 重载</div>`;
    initCodeEditor('pxEd', d.content, edMode(path));
  } catch (e) { toast('读取失败: ' + e.message, true); }
}

async function saveProxyCfg() {
  if (!proxyEditPath) return;
  try {
    await api('POST', `${nodeBase()}/nginx/write`, { path: proxyEditPath, content: editorValue('pxEd') });
    toast('已保存（旧文件已备份 .bak），点「检测」通过后「重载」生效');
  } catch (e) { toast('保存失败: ' + e.message, true); }
}

// 前端文件独立区块：始终显示；目录可在此添加/移除，配好后可上传/更新/浏览
function currentWebTarget() {
  const entry = webEntries()[updWebIdx], node = entry && nodes.find(n => n.id === entry.node);
  if (!entry || !node || !entry.path) return null;
  return { ...entry, label: node.label || node.name || node.id, sourceNode: updNodeId, sourceService: updSvc, viewIndex: updWebIdx,
    base: '/api/nodes/' + encodeURIComponent(entry.node) + '/services/' + encodeURIComponent(entry.service),
    key: JSON.stringify([updNodeId, updSvc, entry.node, entry.service, entry.scope, entry.path]) };
}

function webTargetIsCurrent(target) {
  const current = currentWebTarget();
  return !!(target && current && target.key === current.key && selId === updNodeId && target.sourceNode === updNodeId && target.sourceService === updSvc && document.getElementById('updDrawer').classList.contains('open'));
}

function webUploadAllowed(target, notify, folder = false) {
  const node = target && nodes.find(n => n.id === target.node);
  const message = !canManageFilesAndBackups() ? '当前账号无权更新前端文件。'
    : !target || !webTargetIsCurrent(target) ? '上传目标已变化，请重新打开目标服务并选择文件。'
    : !node || !node.online ? '节点已离线，请等待 Agent 重新连接后重试。'
    : !node.web_backups ? '请先升级 Agent，再使用自动压缩备份的前端更新功能。'
    : folder && !node.web_directory_sync ? '目标 Agent 尚不支持前端整目录替换，请先升级 Agent。'
    : webUploadActive ? '前端更新正在进行，请完成后再上传。'
    : webRollbackBusy.size ? '前端回滚正在进行，请完成后再上传。' : '';
  if (message && notify) toast(message, true);
  return !message;
}

function upgradeWebAgent() {
  const target = currentWebTarget();
  if (!webTargetIsCurrent(target) || target.remote) { toast('请在目标机器的节点页升级 Agent。', true); return; }
  pickAgentUp();
}

function webTreeState(target) {
  if (!webFileTrees.has(target.key)) webFileTrees.set(target.key, { expanded: new Set(), dirs: new Map(), legacy: false, error: null });
  return webFileTrees.get(target.key);
}

function acceptWebTreeRoot(target, data, error) {
  const state = webTreeState(target), root = treeDirectory(state, '');
  root.ticket++; root.busy = false; state.error = error;
  if (error) { root.error = error; return; }
  state.legacy = data.tree !== true;
  if (!state.legacy) { treeAcceptPage(root, data, '', false); return; }
  treeAcceptLegacyList(state, data.files);
}

const webFileTree = {
  state: webTreeState, current: () => true, active: target => webTargetIsCurrent(target) && webListOpen,
  render: target => renderWebFileTree(target),
  query: (target, path, offset) => new URLSearchParams({ scope: target.scope, tree: '1', path, offset: String(offset) }),
  upgradeHint: 'Agent 未返回所请求目录，请升级 Agent 后重试。', clearRootError: true,
};

function loadWebTreeDirectory(target, path, more = false) { return loadTreeDirectory(webFileTree, target, path, more); }

function refreshExpandedWebTree(target, path = '') { return refreshExpandedTree(webFileTree, target, path); }

function webFileTreeHtml(target) {
  const state = webTreeState(target);
  const node = nodes.find(item => item.id === target.node);
  const button = (action, path, text, extra = '') => `<button type="button" data-tree-key="${esc(target.key)}" data-tree-path="${esc(path)}" data-tree-action="${action}" data-role-action="${['edit','delete'].includes(action) ? 'service.file' : ''}" onclick="webTreeAction(this)" ${extra}>${text}</button>`;
  const branch = (path, nested) => {
    const directory = treeDirectory(state, path);
    let rows = directory.entries.map(file => {
      const label = esc(file.name.split('/').pop()), expanded = state.expanded.has(file.name);
      if (file.is_dir && !file.is_link) return `<li role="treeitem" aria-expanded="${expanded}" data-file-path="${esc(file.name)}" style="margin:4px 0;list-style:none">
        ${button('toggle', file.name, (expanded ? '▾' : '▸') + ' 📁 ' + label, `aria-expanded="${expanded}" style="max-width:100%;white-space:normal;text-align:left;overflow-wrap:anywhere"`)}
        ${expanded ? branch(file.name, true) : ''}</li>`;
      return `<li role="treeitem" data-file-path="${esc(file.name)}" style="display:flex;flex-wrap:wrap;align-items:center;gap:4px 10px;margin:5px 0;list-style:none">
        <span style="min-width:0;overflow-wrap:anywhere">${file.is_link ? '🔗' : '📄'} ${label}</span>
        <span style="font-size:11px;color:var(--muted)">${file.is_link ? '符号链接（不展开）' : fmtSize(Number(file.size) || 0)} ${esc(file.mod_time || '')}</span>
        ${!file.is_link && file.editable && assignedRoleAction('service.file', canServiceOperate()) ? button('edit', file.name, '编辑') : ''}
        ${!file.is_link && file.is_regular && node?.file_download && canDownloadServiceFiles() ? button('download', file.name, '下载') : ''}
        ${!file.is_link && assignedRoleAction('service.file', canServiceOperate()) ? button('delete', file.name, '删除', 'class="danger"') : ''}</li>`;
    }).join('');
    if (directory.busy) rows += '<li role="none" style="list-style:none;color:var(--muted);margin:6px 0">正在读取目录…</li>';
    else if (!directory.loaded && !directory.error) rows += '<li role="none" style="list-style:none;color:var(--muted)">等待展开目录…</li>';
    else if (directory.loaded && !directory.entries.length && !directory.error) rows += '<li role="none" style="list-style:none;color:var(--muted);margin:6px 0">空目录</li>';
    if (directory.error) rows += `<li role="none" style="list-style:none;color:var(--bad);overflow-wrap:anywhere">读取失败：${esc(directory.error)} ${button('retry', path, '重试', directory.busy ? 'disabled' : '')}</li>`;
    if (directory.limited) rows += `<li role="none" style="list-style:none;margin:6px 0">${button('more', path, '加载更多', directory.busy ? 'disabled' : '')}<span style="font-size:12px;color:var(--muted)">目录项较多，已显示 ${directory.entries.length} 项；每次最多读取 1000 项。</span></li>`;
    return `<ul role="${nested ? 'group' : 'tree'}" ${nested ? '' : 'aria-label="前端文件目录树"'} style="margin:0;padding-left:${nested ? '20px' : '0'};min-width:0">${rows}</ul>`;
  };
  const upgrade = svUpgradeRoleReady && canManage() && !target.remote && node && node.online && node.preserve_upgrade
    ? '<button type="button" id="webTreeUpgradeAgent" onclick="upgradeWebAgent()">升级 Agent</button>' : '';
  return (state.legacy ? '<div class="d-note" style="color:var(--warn)">旧 Agent 仅提供部分文件列表，可能缺少空目录或深层文件；升级 Agent 后支持完整逐层浏览。' + upgrade + '</div>' : '')
    + (canServiceOperate() && node && !node.file_download ? '<div class="d-note" style="color:var(--warn)">文件下载需要更新该节点 Agent。</div>' : '') + branch('', false);
}

function renderWebFileTree(target) {
  const tree = document.getElementById('webFileTreeBody');
  if (!tree || !webTargetIsCurrent(target)) return;
  const active = tree.contains(document.activeElement) ? document.activeElement : null;
  const focus = active && { path: active.dataset.treePath, action: active.dataset.treeAction };
  tree.innerHTML = webFileTreeHtml(target);
  if (focus) {
    const next = [...tree.querySelectorAll('button')].find(button => button.dataset.treePath === focus.path && button.dataset.treeAction === focus.action);
    if (next) next.focus({ preventScroll: true });
  }
}

async function webTreeAction(button) {
  const target = currentWebTarget();
  if (!webTargetIsCurrent(target) || target.key !== button.dataset.treeKey) { toast('目标已变化，请重新打开文件目录。', true); return; }
  const path = button.dataset.treePath || '', action = button.dataset.treeAction, state = webTreeState(target);
  if (action === 'toggle') {
    if (state.expanded.has(path)) state.expanded.delete(path);
    else state.expanded.add(path);
    renderWebFileTree(target);
    if (state.expanded.has(path)) {
      await loadWebTreeDirectory(target, path);
      await refreshExpandedWebTree(target, path);
    }
  } else if (action === 'more' || action === 'retry') {
    if (state.legacy && action === 'retry') { await loadUpdData(); return; }
    await loadWebTreeDirectory(target, path, action === 'more');
    await refreshExpandedWebTree(target, path);
  }
  else if (action === 'edit') await editCfg(path, target.scope, target);
  else if (action === 'download') {
    const file = [...state.dirs.values()].flatMap(directory => directory.entries).find(item => item.name === path);
    if (!canDownloadServiceFiles() || !nodes.find(item => item.id === target.node)?.file_download || !file?.is_regular || file.is_link) return;
    downloadTreeFile(`${target.base}/files/download?${new URLSearchParams({ scope: target.scope, path })}`, path);
  }
  else if (action === 'delete') await delCfg(path, target.scope, target);
}

function toggleWebFileTree() {
  webListOpen = !webListOpen; renderUpd();
  const target = currentWebTarget();
  if (webListOpen && target) refreshExpandedWebTree(target);
}

function webBackupMarker(backup) {
  const at = backup.rollback_at ? '（' + esc(backup.rollback_at) + '）' : '';
  if (backup.rollback_role === 'target') return `<span class="tag running" title="最近一次回滚选用的版本${at}">回滚目标</span>`;
  if (backup.rollback_role === 'before') return `<span class="tag backoff" title="最近一次回滚前自动保存的版本${at}">回滚前备份</span>`;
  return '<span class="d-note">—</span>';
}

function toggleRemoteWebEditor() {
  if (!canManageFilesAndBackups()) return;
  remoteWebEditorOpen = !remoteWebEditorOpen;
  renderUpd();
}

function remoteWebEditorHtml() {
  if (!remoteWebEditorOpen || !canManageFilesAndBackups()) return '';
  // Links stay within one controller: local with local, a child's with that child's.
  const available = nodes.filter(node => node.id !== updNodeId && node.online && nodeOwner(node.id) === nodeOwner(updNodeId));
  if (!available.length) return '<div class="d-note" style="color:var(--warn)">同一控制端下没有其他在线机器；先连接目标 Agent。</div>';
  if (!available.some(node => node.id === remoteWebDraft.node)) remoteWebDraft.node = available[0].id;
  const targetNode = available.find(node => node.id === remoteWebDraft.node);
  const services = (targetNode.services || []).filter(service => (service.web_dirs || []).length);
  if (!services.some(service => service.name === remoteWebDraft.service)) remoteWebDraft.service = '';
  const selectedService = services.find(service => service.name === remoteWebDraft.service);
  const scopes = selectedService ? (selectedService.web_dirs || []).map((path, i) => `<option value="web:${i}" ${remoteWebDraft.scope === 'web:' + i ? 'selected' : ''}>${esc(path)}</option>`).join('') : '';
  return `<div id="remoteWebEditor" class="card" style="background:var(--bg);margin:8px 0;padding:10px 12px">
    <strong>关联其他机器的前端目录</strong>
    <div class="form-grid" style="margin:8px 0">
      <div><label>目标机器</label><select id="remoteWebNode" onchange="remoteWebDraft.node=this.value;remoteWebDraft.service='';renderUpd()">${available.map(node => `<option value="${esc(node.id)}" ${node.id === remoteWebDraft.node ? 'selected' : ''}>${esc(node.label || node.name || node.id)}</option>`).join('')}</select></div>
      <div><label>已有前端服务（可选）</label><select id="remoteWebService" onchange="remoteWebDraft.service=this.value;remoteWebDraft.scope='web:0';renderUpd()"><option value="">自动登记纯前端站点</option>${services.map(service => `<option value="${esc(service.name)}" ${service.name === remoteWebDraft.service ? 'selected' : ''}>${esc(service.label || service.name)}</option>`).join('')}</select></div>
      ${selectedService ? `<div style="grid-column:1/-1"><label>该服务的前端目录</label><select id="remoteWebScope" onchange="remoteWebDraft.scope=this.value">${scopes}</select></div>`
        : `<div style="grid-column:1/-1"><label>目标机器上的绝对路径</label><input id="remoteWebPath" value="${esc(remoteWebDraft.path)}" placeholder="如 /opt/web/site/dist" oninput="remoteWebDraft.path=this.value"></div>`}
    </div>
    <div class="d-note">前端上传、备份和回滚都在目标机器执行；自动登记的纯前端站点不会启动进程。</div>
    <button class="primary" type="button" onclick="saveRemoteWebLink()">保存关联</button><button type="button" onclick="toggleRemoteWebEditor()">取消</button>
  </div>`;
}

async function saveRemoteWebLink() {
  if (!canManageFilesAndBackups() || !remoteWebEditorOpen || !updNodeId || !updSvc) return;
  const node = remoteWebDraft.node, service = remoteWebDraft.service;
  const body = { target_node: node, target_service: service, scope: service ? remoteWebDraft.scope : '', path: service ? '' : remoteWebDraft.path.trim() };
  if (!node || !service && !body.path) { toast('请选择目标机器并填写前端目录', true); return; }
  try {
    const link = await api('POST', `/api/nodes/${encodeURIComponent(updNodeId)}/services/${encodeURIComponent(updSvc)}/remote-web`, body);
    remoteWebEditorOpen = false;
    await loadRemoteWebLinks();
    await refresh();
    const index = webEntries().findIndex(entry => entry.linkId === link.id);
    if (index >= 0) updWebIdx = index;
    await loadUpdData();
    toast('已关联远程前端目录，文件操作将在目标机器执行');
  } catch (e) { toast('关联失败：' + e.message, true); }
}

function webSectionHtml(svc) {
  const entries = webEntries();
  if (!entries.length) {
    return `${remoteWebEditorHtml()}
      <div class="empty-guide"><p>该服务尚未配置前端目录。可添加本机目录，也可关联另一台机器的前端目录；跨机目录的上传、备份和回滚都由目标机器的 Agent 执行。</p>
        <button class="primary" onclick="addWebDir()">＋ 添加前端目录</button>
        <button onclick="toggleRemoteWebEditor()">关联其他机器目录</button></div>`;
  }
  const sel = entries.map((entry, i) => {
    const node = nodes.find(item => item.id === entry.node), service = node && (node.services || []).find(item => item.name === entry.service);
    const note = (service?.web_dir_notes || {})[entry.path] || '';
    const name = note ? note + '（' + baseName(entry.path) + '）' : baseName(entry.path);
    return `<option value="${i}" ${i === updWebIdx ? 'selected' : ''}>${esc(entry.remote ? (node?.label || node?.name || entry.node) + ' · ' + name : name)}</option>`;
  }).join('');
  const cur = entries[updWebIdx]?.path || '';
  const target = currentWebTarget();
  const targetNode = target && nodes.find(n => n.id === target.node);
  const allowed = webUploadAllowed(target, false), disabled = allowed ? '' : 'disabled';
  const folderDisabled = webUploadAllowed(target, false, true) ? '' : 'disabled';
  const result = target && webUploadResults.get(target.key);
  const backupRows = updWebBackups.map(backup => `<tr><td>${esc(backup.mod_time)}</td><td>${fmtSize(backup.size)}</td><td style="white-space:normal;overflow-wrap:anywhere">${esc(backup.path || backup.file)}</td><td>${backupNoteCell(backup)}</td><td>${webBackupMarker(backup)}</td><td>${webRollbackButton(backup)} ${backupMore('web', backup)}</td></tr>`).join('');
  return `
    ${remoteWebEditorHtml()}
    <section class="form-sec"><h3>前端目录</h3>
    <div class="responsive-toolbar" style="margin-bottom:8px">
      <select id="webDirSelect" onchange="updWebIdx=parseInt(this.value,10);loadUpdData()">${sel}</select>
      <button type="button" id="webDirNoteBtn" onclick="editWebDirNote()" ${assignedRoleAction('service.edit', canServiceOperate()) && targetNode && targetNode.web_dir_notes ? '' : 'disabled'} title="${assignedRoleAction('service.edit', canServiceOperate()) && targetNode && targetNode.web_dir_notes ? '给所选前端目录设置显示备注，不改变实际路径' : '请先升级目标 Agent，再设置前端目录备注'}">设置备注</button>
      <button id="webUploadDirBtn" class="primary" onclick="pickWebUp(true)" ${folderDisabled}>上传文件夹（完整替换）</button>
      <button id="webUploadFilesBtn" onclick="pickWebUp(false)" ${disabled}>上传文件</button>
      <button onclick="renameWebDir()">重命名目录</button>
      <button onclick="addWebDir()">＋ 添加目录</button>
      <button onclick="toggleRemoteWebEditor()">关联其他机器目录</button>
      <button class="danger" data-role-action="${target?.remote ? 'service.file' : 'service.edit'}" onclick="removeWebDir()">移除目录</button>
    </div>
    <div class="d-note">${target?.remote ? '远程机器 ' + esc(target.label) + ' · ' : ''}${esc(cur)}　更新前先备份旧目录；上传文件夹会完整替换并清理旧资源，上传文件只覆盖所选文件。空目录首次发布跳过备份。</div>
    ${targetNode && !targetNode.web_backups ? `<div class="d-note" style="color:var(--bad)">目标 Agent 尚不支持前端自动备份，请先升级目标 Agent 后再上传更新。
      ${svUpgradeRoleReady && canManage() && !target.remote && targetNode.online && targetNode.preserve_upgrade ? '<button id="webUpgradeAgentBtn" onclick="upgradeWebAgent()">升级 Agent</button>' : target.remote ? '请到目标机器节点页升级。' : !targetNode.preserve_upgrade ? '旧版 Agent 请安排维护后升级。' : ''}</div>` : ''}
    ${targetNode && targetNode.web_backups && !targetNode.web_directory_sync ? `<div class="d-note" style="color:var(--warn)">目标 Agent 尚不支持完整替换前端目录；单文件上传仍可使用。${target.remote ? '请到目标机器节点页升级。' : canManage() && targetNode.preserve_upgrade ? '<button onclick="upgradeWebAgent()">升级 Agent</button>' : ''}</div>` : ''}
    ${result ? `<div id="webUploadResult" role="status" style="white-space:pre-wrap;overflow-wrap:anywhere;margin:8px 0;color:${result.error ? 'var(--bad)' : 'var(--text)'}">${esc(result.message)}</div>` : ''}
    </section>
    <section class="form-sec"><h3>最近备份<small class="d-note" style="margin-left:8px;font-weight:400">最多显示 5 份</small></h3>
    ${backupDeleteSupportHtml('web')}
    ${targetNode && !targetNode.web_rollback ? '<div class="d-note">前端目录回滚需要升级目标 Agent；现有备份仍可按路径手工恢复。</div>' : ''}
    ${updWebBackupDir ? `<div class="d-note">备份目录：${esc(updWebBackupDir)}</div>` : ''}
    ${updWebMarkerErr ? `<div class="d-note" style="color:var(--warn)">读取回滚标识失败：${esc(updWebMarkerErr)}</div>` : ''}
    ${updWebBackupErr ? `<div class="d-note" style="color:var(--bad)">读取备份失败：${esc(updWebBackupErr)}</div>` : backupRows
      ? `<div class="table-scroll"><table id="webBackupTable"><thead><tr><th>备份时间</th><th>大小</th><th>备份路径</th><th>备注</th><th>标识</th><th>操作</th></tr></thead><tbody>${backupRows}</tbody></table></div>`
      : '<div class="d-note">暂无备份。更新成功创建的压缩包可按路径在目标机器上手工找回。</div>'}
    </section>
    <section class="form-sec"><h3 style="margin-bottom:8px"><button id="webTreeToggle" type="button" aria-expanded="${webListOpen}" onclick="toggleWebFileTree()">${webListOpen ? '▾' : '▸'} 文件目录树</button></h3>
    ${webListOpen && target ? `<div id="webFileTreeBody">${webFileTreeHtml(target)}</div>` : ''}
    </section>`;
}

// 在抽屉里直接增删前端目录（改的是服务定义的 web_dirs，文件本身不动）
async function mutateWebDirs(fn) {
  try {
    const d = await api('GET', svcBase(updSvc));
    const s = d.spec;
    s.web_dirs = fn(s.web_dirs || []);
    if (!s.web_dirs.length) delete s.web_dirs;
    pruneWebDirNotes(s);
    await api('PUT', svcBase(updSvc), s);
    toast('前端目录配置已更新');
    await refresh();
    loadUpdData();
  } catch (e) { toast('保存失败: ' + e.message, true); }
}

function pruneWebDirNotes(spec) {
  if (!spec.web_dir_notes) return;
  const configured = new Set(spec.web_dirs || []);
  for (const path of Object.keys(spec.web_dir_notes)) if (!configured.has(path)) delete spec.web_dir_notes[path];
  if (!Object.keys(spec.web_dir_notes).length) delete spec.web_dir_notes;
}

async function editWebDirNote() {
  const target = currentWebTarget(), node = target && nodes.find(n => n.id === target.node);
  if (!assignedRoleAction('service.edit', canServiceOperate()) || !target || !node || !node.web_dir_notes || !webTargetIsCurrent(target)) { toast('目标已变化或 Agent 尚不支持前端目录备注。', true); return; }
  const service = (node.services || []).find(item => item.name === target.service);
  const oldNote = (service?.web_dir_notes || {})[target.path] || '';
  const answer = prompt(`设置前端目录显示备注（可留空清除）：\n${target.path}\n下拉框会显示“备注（${baseName(target.path)}）”，实际路径不变。`, oldNote);
  if (answer === null) return;
  const note = answer.trim();
  if ([...note].length > 100) { toast('前端目录备注最多 100 字', true); return; }
  try {
    const data = await api('GET', target.base);
    if (!webTargetIsCurrent(target) || !data.spec || !(data.spec.web_dirs || []).includes(target.path)) throw new Error('目标目录已变化，请刷新后重试');
    const spec = data.spec;
    spec.web_dir_notes = { ...(spec.web_dir_notes || {}) };
    if (note) spec.web_dir_notes[target.path] = note;
    else delete spec.web_dir_notes[target.path];
    pruneWebDirNotes(spec);
    await api('PUT', target.base, spec);
    toast(note ? '前端目录备注已保存' : '前端目录备注已清除');
    await refresh();
    await loadUpdData();
  } catch (e) { toast('保存前端目录备注失败：' + e.message, true); }
}

async function addWebDir() {
  const p = prompt('输入前端目录在目标机器上的绝对路径：\n如 D:\\web\\chs-ui\\dist（目录不存在也可以，上传时自动创建）');
  if (p === null || !p.trim()) return;
  const path = p.trim();
  await mutateWebDirs(dirs => { if (!dirs.includes(path)) dirs.push(path); return dirs; });
  updWebIdx = (updSvcStatus().web_dirs || []).length - 1;
  loadUpdData();
}

async function removeWebDir() {
  const target = currentWebTarget();
  if (!target) return;
  if (!confirm(`从服务配置中移除前端目录？\n${target.label} · ${target.path}\n（只移除关联，目录和文件本身不会被删除）`)) return;
  if (target.remote) {
    try {
      await api('DELETE', `/api/nodes/${encodeURIComponent(updNodeId)}/services/${encodeURIComponent(updSvc)}/remote-web/${encodeURIComponent(target.linkId)}`);
      updWebIdx = 0;
      await loadRemoteWebLinks();
      await loadUpdData();
      toast('远程前端关联已移除，目标目录文件保留');
    } catch (e) { toast('移除关联失败：' + e.message, true); }
    return;
  }
  const idx = updWebIdx;
  updWebIdx = 0;
  await mutateWebDirs(dirs => { dirs.splice(idx, 1); return dirs; });
}

function pickWebUp(dir) {
  const target = currentWebTarget();
  if (!webUploadAllowed(target, true, !!dir)) return;
  webUploadSelections[dir ? 'dir' : 'files'] = { ...target, zipMode: !!dir };
  const el = document.getElementById(dir ? 'webUpDir' : 'webUpFiles');
  el.value = '';
  el.click();
}

function stripTopRel(f) {
  if (f.webkitRelativePath) {
    const parts = f.webkitRelativePath.split('/');
    return parts.length > 1 ? parts.slice(1).join('/') : f.webkitRelativePath;
  }
  return f.name;
}

async function webUploadFiles(files, isDir) {
  const selection = isDir ? 'dir' : 'files', target = webUploadSelections[selection];
  webUploadSelections[selection] = null;
  if (!files.length) return;
  if (!webUploadAllowed(target, true, !!isDir)) return;
  if (!confirm(`更新 ${target.label} / ${target.service} 的前端目录？\n${target.path}\n先自动压缩备份整个旧目录，再上传 ${files.length} 个文件。\n${target.zipMode ? '文件夹上传：完整替换旧前端目录，旧文件仅保留在 ZIP 备份中。' : '单文件上传：仅覆盖所选文件，旧目录保留；更新前已有整目录 ZIP 备份。'}`)) return;
  webUploadActive = target;
  let backupPath = '', uploaded = false;
  const show = (message, error = false) => {
    webUploadResults.set(target.key, { message, error });
    if (webTargetIsCurrent(target)) renderUpd();
  };
  show('正在自动压缩备份旧前端目录…');
  try {
    const prepared = await api('POST', `${target.base}/webdir/backup`, { scope: target.scope });
    if (!prepared || typeof prepared.backup_id !== 'string' || !prepared.backup_id || (!prepared.skipped && (!prepared.backup || typeof prepared.backup.path !== 'string' || !prepared.backup.path))) throw new Error('备份结果不完整，已停止上传。');
    backupPath = prepared.backup && prepared.backup.path || '';
    const backupMessage = backupPath ? '更新前备份：' + backupPath : '目标目录为空或不存在，首次发布无需备份。';
    show(backupMessage + '\n正在上传新前端文件…');
    if (target.zipMode) {
      uploaded = true;
      const d = await zipUpload(`${target.base}/file`, files, stripTopRel,
        { path: '', scope: target.scope, web_backup_id: prepared.backup_id, sync_directory: '1' }, `前端 ${baseName(target.path)}`);
      show(`已解压 ${d.extracted} 个文件。\n${backupMessage}`);
    } else {
      let i = 0;
      for (const f of files) {
        i++;
        const rel = isDir ? stripTopRel(f) : f.name;
        const fd = new FormData();
        fd.append('path', rel);
        fd.append('scope', target.scope);
        fd.append('web_backup_id', prepared.backup_id);
        fd.append('file', f);
        uploaded = true;
        await uploadWithProgress(`${target.base}/file`, fd, `(${i}/${files.length}) ${rel}`);
      }
      show(`已上传 ${files.length} 个文件。\n${backupMessage}`);
    }
    toast(`${target.label} / ${target.service}：前端更新完成` + (backupPath ? '\n备份：' + backupPath : '（首次发布，无旧目录备份）'));
  } catch (e) {
    const message = (uploaded ? '上传失败：' : '未上传文件：') + e.message + (backupPath ? '\n更新前备份仍保留：' + backupPath : '');
    show(message, true); toast(`${target.label} / ${target.service}：` + message, true);
  } finally {
    webUploadActive = null; progHide();
    if (uploaded) refreshServiceTimes();
    if (webTargetIsCurrent(target)) { renderUpd(); loadUpdData(); }
    else if (updNodeId === selId && document.getElementById('updDrawer').classList.contains('open')) renderUpd();
  }
}

async function renameWebDir() {
  const target = currentWebTarget();
  if (!target) return;
  const cur = target.path;
  const nn = prompt(`将目录 ${cur} 整体重命名为（只填新文件夹名）：\n服务定义中的前端路径会同步更新，旧备份也会迁移。若 nginx 等外部配置引用了旧路径，请另行修改。`, baseName(cur) + '_bak');
  if (nn === null || !nn.trim()) return;
  try {
    const d = await api('POST', `${target.base}/webdir/rename`,
      { scope: target.scope, new_name: nn.trim() });
    toast(`已重命名为 ${nn.trim()}`);
    await refresh();
    await loadUpdData();
  } catch (e) { toast('重命名失败: ' + e.message, true); }
}
