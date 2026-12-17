// ---- Nginx 管理抽屉 ----
let ngInfo = null, ngFiles = [], ngConfDir = '', ngView = 'main', ngEditPath = null, ngOut = '';
let ngSetupMode = null; // 'install' uploads a package; 'existing' reads or fills in paths
let ngNodeId = null, ngSession = 0, ngLoadTicket = 0, ngReadTicket = 0, ngViewEpoch = 0, ngEditContext = null, ngSetupTarget = null, ngSetupBusy = false, ngUploadActive = null, ngConfigStale = false;
const ngFileTrees = new Map(), ngUploadSelections = { files: null, dir: null, binFiles: null, binDir: null };

function nodeBase() { return `/api/nodes/${selId}`; }

// How the Agent's watch over the proxy stands, from the proxy's status.
function proxyAutoRestartText(data) {
  const cfg = (data && data.config) || {};
  if (!cfg.auto_restart) return '未开启';
  if (data.watch_failures > 0) return `重试中（已失败 ${data.watch_failures} 次${data.watch_retry_in_sec ? `，约 ${data.watch_retry_in_sec}s 后重试` : ''}${data.watch_restarts ? ` · 已拉起 ${data.watch_restarts} 次` : ''}）`;
  if (data.running && data.watch_armed) return `守护中${data.watch_restarts ? `（已自动拉起 ${data.watch_restarts} 次）` : ''}`;
  if (data.watch_manual_stop) return '已暂停（人工停止，启动后恢复）';
  if (data.watch_armed && !data.running) return '待拉起';
  return '已开启（启动后进入守护）';
}

async function openNginx() {
  ngNodeId = selId; ngSession++; ngLoadTicket++; ngReadTicket++; ngViewEpoch++;
  ngInfo = null; ngConfDir = ''; ngFiles = []; ngEditContext = null; ngConfigStale = false;
  ngView = 'main'; ngEditPath = null; ngOut = ''; ngSetupMode = null;
  const n = nodes.find(x => x.id === selId) || {};
  document.getElementById('ngTitle').textContent = `反向代理 · ${n.label || n.name || ''}`;
  openDrawer('ngDrawer');
  document.getElementById('ngBody').innerHTML = '<div class="empty">加载中…</div>';
  await loadNginx();
}

async function loadNginx() {
  const node = ngNodeId, session = ngSession, ticket = ++ngLoadTicket, epoch = ngViewEpoch;
  if (!node || node !== selId || !document.getElementById('ngDrawer').classList.contains('open')) return;
  const valid = () => node === ngNodeId && node === selId && session === ngSession && ticket === ngLoadTicket && document.getElementById('ngDrawer').classList.contains('open');
  const base = '/api/nodes/' + encodeURIComponent(node) + '/nginx';
  try {
    const info = await api('GET', base);
    if (!valid()) return;
    ngInfo = info; ngConfDir = (info.config || {}).conf_dir || ''; ngFiles = [];
    if (info.configured || info.conf_ok) {
      try {
        const f = await api('GET', base + '/files?tree=1&path=&offset=0');
        if (!valid()) return;
        const returnedRoot = f.conf_dir || f.dir || '', expectedRoot = (info.config || {}).conf_dir || '';
        if (returnedRoot && expectedRoot && returnedRoot !== expectedRoot) { ngConfigStale = true; throw new Error('反向代理配置根目录已变化，请刷新目录树后再操作。'); }
        ngConfigStale = false;
        ngFiles = f.files || [];
        ngConfDir = f.conf_dir || f.dir || (info.config || {}).conf_dir || '';
        acceptNgTreeRoot(ngTarget(), f);
      } catch (e) {
        if (!valid()) return;
        const directory = treeDirectory(ngTreeState(ngTarget()), ''); directory.error = e.message; directory.busy = false;
      }
    }
    if (!valid() || epoch !== ngViewEpoch) return;
    if (!info.configured && !info.conf_ok) { ngConfigStale = false; ngView = 'setup'; }
    ngRender();
    if (ngView === 'main') await refreshExpandedNgTree(ngTarget());
  } catch (e) {
    if (valid() && epoch === ngViewEpoch) document.getElementById('ngBody').innerHTML = agentTooOld(e.message);
  }
}

function ngTarget() {
  if (!ngNodeId || !ngInfo) return null;
  const cfg = ngInfo.config || {}, type = cfg.type || 'nginx';
  const root = ngConfDir || cfg.conf_dir || (cfg.conf_file || '').replace(/[\\/][^\\/]*$/, '');
  const node = nodes.find(item => item.id === ngNodeId);
  return { node: ngNodeId, session: ngSession, type, root, label: node && (node.label || node.name) || ngNodeId,
    key: JSON.stringify([ngNodeId, type, root, cfg.bin || '', cfg.prefix || '', cfg.conf_file || '', cfg.conf_dir || '']),
    base: '/api/nodes/' + encodeURIComponent(ngNodeId) + '/nginx' };
}

function ngTargetIsCurrent(target) {
  const current = ngTarget();
  return !!(target && current && target.node === selId && target.session === ngSession && target.key === current.key && document.getElementById('ngDrawer').classList.contains('open'));
}

function ngCanWrite(target, notify = false) {
  const node = target && nodes.find(item => item.id === target.node);
  const message = !svUpgradeRoleReady || !canProxyOperate() ? '当前账号无权修改反向代理配置。'
    : !ngTargetIsCurrent(target) ? '反向代理目标已变化，请重新打开目标机器的管理界面。'
    : ngConfigStale ? '反向代理配置已变化，请刷新目录树后再操作。'
    : !node || !node.online ? '目标节点已离线。' : '';
  if (message && notify) toast(message, true);
  return !message;
}

function ngTreeState(target) {
  if (!ngFileTrees.has(target.key)) ngFileTrees.set(target.key, { expanded: new Set(), dirs: new Map(), legacy: false });
  const state = ngFileTrees.get(target.key);
  if (state.session !== target.session) {
    state.session = target.session;
    state.dirs.forEach(directory => { directory.ticket++; directory.busy = false; });
  }
  return state;
}

function refreshNgUploadControls() {
  if (!ngTargetIsCurrent(ngTarget())) return;
  const blocked = !ngCanWrite(ngTarget()) || !!ngUploadActive || ngSetupBusy;
  const node = nodes.find(item => item.id === ngNodeId) || {}, installable = !!node.nginx_install;
  const unsupported = input => (input.id === 'ngi_deploy' && !installable) || (['ng_auto_restart', 'ngi_auto_restart'].includes(input.id) && !node.proxy_auto_restart);
  if (ngView === 'setup') document.querySelectorAll('#ngBody input,#ngBody select,#ngBody button').forEach(input => {
    const action = input.getAttribute('onclick') || '';
    if (input.name === 'ng_mode') input.disabled = !!ngUploadActive || ngSetupBusy;
    else if (action !== "ngRender('main')") input.disabled = blocked || (action.startsWith('pickNgBin(') && !ngInfo.configured) || unsupported(input);
  });
  else if (ngView === 'main') document.querySelectorAll('#ngBody button').forEach(button => { if ((button.getAttribute('onclick') || '').startsWith('pickNgUp(') || ['upload', 'rename-dir', 'delete-dir', 'rename-file'].includes(button.dataset.ngTreeAction)) button.disabled = blocked; });
}

function acceptNgTreeRoot(target, data) {
  const state = ngTreeState(target), root = treeDirectory(state, '');
  root.ticket++; root.busy = false; state.legacy = data.tree !== true;
  if (!state.legacy) {
    if (data.path !== '') { root.error = 'Agent 返回了不匹配的配置目录。'; return; }
    treeAcceptPage(root, data, '', false); return;
  }
  treeAcceptLegacyList(state, data.files);
}

const ngFileTree = {
  state: ngTreeState, current: ngTargetIsCurrent, active: target => ngTargetIsCurrent(target) && ngView === 'main',
  render: target => renderNgFileTree(target),
  query: (target, path, offset) => new URLSearchParams({ tree: '1', path, offset: String(offset) }),
  check: (data, target) => {
    if ((data.conf_dir || data.dir || target.root) !== target.root) { ngConfigStale = true; throw new Error('配置根目录已变化，请刷新目录树后重试。'); }
  },
  upgradeHint: 'Agent 未返回所请求目录，请升级 Agent 或重新打开管理界面。', errorNeedsCurrent: true, skipLinks: true,
};

function loadNgTreeDirectory(target, path, more = false) { return loadTreeDirectory(ngFileTree, target, path, more); }

function refreshExpandedNgTree(target, path = '') { return refreshExpandedTree(ngFileTree, target, path); }

function ngTreeEntry(target, path) {
  if (!target) return null;
  for (const directory of ngTreeState(target).dirs.values()) { const file = directory.entries.find(item => item.name === path); if (file) return file; }
  return null;
}

function ngFileTreeHtml(target) {
  const state = ngTreeState(target), writable = ngCanWrite(target);
  const node = nodes.find(item => item.id === target.node), directoryManage = writable && node && node.nginx_dir_manage;
  const fileRename = writable && node && node.nginx_file_rename;
  // Browsing only reads (the proxy menu); every other tree button changes files.
  const button = (action, path, label, extra = '') => `<button type="button" data-ng-tree-key="${esc(target.key)}" data-ng-tree-path="${esc(path)}" data-ng-tree-action="${action}" data-role-action="${['toggle','more','retry'].includes(action) ? '' : 'proxy.manage'}" onclick="ngTreeAction(this)" ${extra}>${label}</button>`;
  const branch = (path, nested) => {
    const directory = treeDirectory(state, path);
    let rows = directory.entries.map(file => {
      const label = esc(file.name.split('/').pop()), expanded = state.expanded.has(file.name);
      if (file.is_dir && !file.is_link) return `<li role="treeitem" data-ng-file-path="${esc(file.name)}" aria-expanded="${expanded}" style="list-style:none;margin:5px 0">
        ${button('toggle', file.name, (expanded ? '▾' : '▸') + ' 📁 ' + label, `aria-expanded="${expanded}" style="max-width:100%;white-space:normal;text-align:left;overflow-wrap:anywhere"`)}
        ${writable ? button('upload', file.name, '上传文件', `title="上传文件到 ${esc(file.name)}" ${ngUploadActive ? 'disabled' : ''}`) : ''}
        ${directoryManage ? button('rename-dir', file.name, '重命名', ngUploadActive ? 'disabled' : '')
          + button('delete-dir', file.name, '删除', `class="danger" ${ngUploadActive ? 'disabled' : ''}`) : ''}${expanded ? branch(file.name, true) : ''}</li>`;
      return `<li role="treeitem" data-ng-file-path="${esc(file.name)}" style="list-style:none;display:flex;flex-wrap:wrap;align-items:center;gap:4px 10px;margin:5px 0">
        <span style="min-width:0;overflow-wrap:anywhere">${file.is_link ? '🔗' : '📄'} ${label}</span><span style="font-size:11px;color:var(--muted)">${file.is_link ? '符号链接（不展开）' : fmtSize(Number(file.size) || 0)} ${esc(file.mod_time || '')}</span>
        ${!file.is_dir && !file.is_link && file.editable && writable ? button('edit', file.name, '编辑') : ''}
        ${!file.is_dir && !file.is_link && file.is_regular && fileRename ? button('rename-file', file.name, '重命名', ngUploadActive ? 'disabled' : '') : ''}
        ${!file.is_dir && !file.is_link && file.is_regular && writable && node?.file_download ? button('download', file.name, '下载') : ''}
        ${!file.is_dir && !file.is_link && writable ? button('delete', file.name, '删除', 'class="danger"') : ''}</li>`;
    }).join('');
    if (directory.busy) rows += '<li role="none" style="list-style:none;color:var(--muted)">正在读取目录…</li>';
    else if (directory.loaded && !directory.entries.length && !directory.error) rows += '<li role="none" style="list-style:none;color:var(--muted)">空目录</li>';
    if (directory.error) rows += `<li role="none" style="list-style:none;color:var(--bad);overflow-wrap:anywhere">读取失败：${esc(directory.error)} ${button('retry', path, '重试', directory.busy ? 'disabled' : '')}</li>`;
    if (directory.limited) rows += `<li role="none" style="list-style:none">${button('more', path, '加载更多', directory.busy ? 'disabled' : '')}<span class="d-note">已显示 ${directory.entries.length} 项，每页最多 1000 项。</span></li>`;
    return `<ul role="${nested ? 'group' : 'tree'}" ${nested ? '' : 'aria-label="反向代理配置文件目录树"'} style="margin:0;min-width:0;padding-left:${nested ? 20 : 0}px">${rows}</ul>`;
  };
  const upgrade = writable && canManage() && node && node.preserve_upgrade ? '<button id="ngTreeUpgradeAgent" type="button" onclick="upgradeNgTreeAgent()">升级 Agent</button>' : '';
  const missing = writable && node ? [!node.nginx_dir_manage ? '目录重命名/删除' : '', !node.nginx_file_rename ? '文件重命名' : '', !node.file_download ? '文件下载' : ''].filter(Boolean) : [];
  return (state.legacy ? '<div class="d-note" style="color:var(--warn)">旧 Agent 仅返回部分平铺文件，可能缺少空目录或深层文件；升级 Agent 后可完整逐层浏览。' + upgrade + '</div>' : '')
    + (missing.length ? '<div class="d-note" style="color:var(--warn)">' + missing.join('、') + '需要更新该节点 Agent。' + (state.legacy ? '' : upgrade) + '</div>' : '') + branch('', false);
}

function renderNgFileTree(target) {
  const tree = document.getElementById('ngFileTreeBody');
  if (!tree || !ngTargetIsCurrent(target) || ngView !== 'main') return;
  const active = tree.contains(document.activeElement) && document.activeElement;
  const focus = active && { action: active.dataset.ngTreeAction, path: active.dataset.ngTreePath };
  tree.innerHTML = ngFileTreeHtml(target);
  if (focus) { const button = [...tree.querySelectorAll('button')].find(item => item.dataset.ngTreeAction === focus.action && item.dataset.ngTreePath === focus.path); if (button) button.focus({ preventScroll: true }); }
}

async function ngRefreshFiles() {
  const target = ngTarget();
  if (!ngTargetIsCurrent(target) || ngView !== 'main') return;
  if (ngConfigStale || ngTreeState(target).legacy) { await loadNginx(); return; }
  await loadNgTreeDirectory(target, ''); await refreshExpandedNgTree(target);
}

function upgradeNgTreeAgent() { if (canManage() && ngCanWrite(ngTarget(), true)) pickAgentUp(); }

async function ngTreeAction(button) {
  const target = ngTarget(), path = button.dataset.ngTreePath || '', action = button.dataset.ngTreeAction;
  if (!ngTargetIsCurrent(target) || ngView !== 'main' || target.key !== button.dataset.ngTreeKey) { toast('目录目标已变化，请重新打开反向代理管理。', true); return; }
  const state = ngTreeState(target), file = ngTreeEntry(target, path);
  if (action === 'toggle') {
    if (!file || !file.is_dir || file.is_link) return;
    if (state.expanded.has(path)) state.expanded.delete(path); else state.expanded.add(path);
    renderNgFileTree(target);
    if (state.expanded.has(path)) { await loadNgTreeDirectory(target, path); await refreshExpandedNgTree(target, path); }
  } else if (action === 'more' || action === 'retry') {
    if (ngConfigStale || state.legacy) { await loadNginx(); return; }
    await loadNgTreeDirectory(target, path, action === 'more'); await refreshExpandedNgTree(target, path);
  } else if (action === 'upload') {
    if (!file || !file.is_dir || file.is_link || !ngCanWrite(target, true)) return;
    pickNgUp(false, path);
  } else if (action === 'rename-dir') {
    if (!file || !file.is_dir || file.is_link || !nodes.find(item => item.id === target.node)?.nginx_dir_manage || !ngCanWrite(target, true) || ngUploadActive) return;
    const name = prompt('重命名文件夹 ' + path + '：', path.split('/').pop());
    if (name === null || name.trim() === path.split('/').pop()) return;
    if (!name.trim() || name.includes('/') || name.includes('\\')) { toast('请填写单层文件夹名', true); return; }
    if (!confirm(`确认重命名 ${target.root}/${path} 为 ${name.trim()}？\n引用旧目录的反向代理规则需要同步修改，再检测配置并重载。`)) return;
    try {
      const result = await api('POST', `${target.base}/rename-dir`, { path, new_name: name.trim() });
      toast('已重命名目录：' + (result.path || name.trim()));
      if (ngTargetIsCurrent(target) && ngView === 'main') { ngFileTrees.delete(target.key); await loadNginx(); }
    } catch (e) { toast('重命名目录失败：' + e.message, true); }
  } else if (action === 'delete-dir') {
    if (!file || !file.is_dir || file.is_link || !nodes.find(item => item.id === target.node)?.nginx_dir_manage || !ngCanWrite(target, true) || ngUploadActive) return;
    if (!confirm(`确认删除 ${target.root}/${path}？\n该文件夹及其中所有文件、子文件夹都会被永久删除。请核对路径；如反向代理规则仍引用它，需修改配置并检测、重载。`)) return;
    try {
      await api('POST', `${target.base}/delete-dir`, { path });
      toast('已删除目录：' + path);
      if (ngTargetIsCurrent(target) && ngView === 'main') {
        removeTreeEntry(ngTreeState(target), path, true);
        renderNgFileTree(target);
      }
    } catch (e) { toast('删除目录失败：' + e.message, true); }
  } else if (action === 'rename-file') {
    if (!file || file.is_dir || file.is_link || !file.is_regular || !nodes.find(item => item.id === target.node)?.nginx_file_rename || !ngCanWrite(target, true) || ngUploadActive) return;
    const oldName = path.split('/').pop();
    const name = prompt('重命名文件 ' + path + '：', oldName);
    if (name === null || name.trim() === oldName) return;
    if (!name.trim() || name.includes('/') || name.includes('\\')) { toast('请填写单层文件名', true); return; }
    if (!confirm(`确认重命名 ${target.root}/${path} 为 ${name.trim()}？\n若反向代理配置引用旧文件名，需同步修改后检测配置并重载。`)) return;
    try {
      const result = await api('POST', `${target.base}/rename-file`, { path, new_name: name.trim() });
      toast('已重命名文件：' + (result.path || name.trim()));
      if (ngTargetIsCurrent(target) && ngView === 'main') await ngRefreshFiles();
    } catch (e) { toast('重命名文件失败：' + e.message, true); }
  } else if (action === 'download') {
    if (!file || !file.is_regular || file.is_link || !nodes.find(item => item.id === target.node)?.file_download || !ngCanWrite(target, true)) return;
    downloadTreeFile(`${target.base}/download?${new URLSearchParams({ path })}`, path);
  } else if (action === 'edit') await ngEdit(path);
  else if (action === 'delete') await ngDelFile(path);
}

function ngRender(view) {
  if (!ngTargetIsCurrent(ngTarget())) return;
  if (view) { ngView = view; ngViewEpoch++; ngReadTicket++; ngEditContext = null; }
  if (ngView === 'setup') { ngRenderSetup(); return; }
  if (ngView !== 'main') return;
  const cfg = (ngInfo && ngInfo.config) || {};
  const isCrest = cfg.type === 'crest';
  const target = ngTarget(), disabled = ngCanWrite(target) ? '' : 'disabled';
  const body = document.getElementById('ngBody'), sub = body.dataset.ngKey === target.key && document.getElementById('ng_subdir') ? document.getElementById('ng_subdir').value : '';
  body.dataset.ngKey = target.key;
  document.getElementById('ngBody').innerHTML = `
    <section class="form-sec"><h3>操作</h3>
    <div class="d-note">类型: ${esc(cfg.type || 'nginx')} · 程序: ${esc(cfg.bin || '')}${ngInfo && ngInfo.bin_ok ? '' : ' <span style="color:var(--bad)">（路径不存在或不可执行，请点右上角"设置"检查）</span>'}
      ${isCrest ? ` · 配置文件: ${esc(cfg.conf_file || '')}${ngInfo && ngInfo.file_ok ? '' : ' <span style="color:var(--bad)">（不存在）</span>'}` : ` · 配置目录: ${esc(ngConfDir || cfg.conf_dir || '')}`} · 自动拉起: ${esc(proxyAutoRestartText(ngInfo))}</div>
    ${cfg.auto_restart && ngInfo && ngInfo.watch_last_error ? `<div class="err-text" style="margin:0 0 10px">最近自动拉起失败：${esc(ngInfo.watch_last_error)}</div>` : ''}
    <div class="responsive-toolbar" style="margin-bottom:10px">
      <button onclick="ngExec('test')" ${disabled}>检测配置 (-t)</button>
      <button class="primary" onclick="ngReload()" ${disabled}>重载 (reload)</button>
      ${isCrest ? `<button onclick="ngExec('status')" ${disabled}>运行状态</button>` : ''}
      ${isCrest && canProxyOperate() ? `<button onclick="openCrestConsole()" ${ngInfo && ngInfo.running && ngInfo.console_configured && nodes.find(item => item.id === selId)?.crest_console ? '' : 'disabled title="请先在设置中填写 Crest 管理页面 URL 并启动 Crest"'}>页面</button>` : ''}
      <button onclick="ngExec('version')" ${disabled}>版本</button>
    </div>
    ${ngOut ? `<div style="font-size:12px;margin-bottom:12px">${textOutputHtml(ngOut, ngOut.includes('[失败]') || ngOut.startsWith('执行失败'))}</div>` : ''}
    </section>
    <section class="form-sec"><h3>配置文件<small class="d-note" style="margin-left:8px;font-weight:400">改完先“检测配置”再“重载”生效</small></h3>
    <div class="responsive-toolbar" style="margin-bottom:8px">
      <button onclick="pickNgUp(false)" ${disabled || (ngUploadActive ? 'disabled' : '')}>上传文件</button>
      <button onclick="pickNgUp(true)" ${disabled || (ngUploadActive ? 'disabled' : '')}>上传文件夹</button>
      ${upModeSel()}
      <input id="ng_subdir" placeholder="目标子目录（可选）" value="${esc(sub)}"
        style="width:150px;padding:4px 8px;font-size:12px;border:1px solid var(--border);border-radius:6px">
      <span class="d-note" style="display:inline;margin:0">保持目录结构，同名旧文件自动 .bak</span>
    </div>
    <button id="ngRefreshFilesBtn" onclick="ngRefreshFiles()" style="margin-bottom:8px">刷新目录树</button>
    <div id="ngFileTreeBody">${ngFileTreeHtml(target)}</div><div style="height:10px"></div></section>`;
}

function pickNgUp(dir, targetSubdir) {
  const target = ngTarget();
  if (!ngCanWrite(target, true) || ngView !== 'main') return;
  if (ngUploadActive) { toast('反向代理文件正在上传，请稍候。', true); return; }
  const sub = targetSubdir === undefined ? (document.getElementById('ng_subdir').value || '').trim().replace(/^[\/\\]+|[\/\\]+$/g, '') : targetSubdir;
  ngUploadSelections[dir ? 'dir' : 'files'] = { target, sub, zipMode: dir && upMode() === 'zip' };
  const el = document.getElementById(dir ? 'ngUpDir' : 'ngUpFiles');
  el.value = '';
  el.click();
}

async function ngUploadFiles(files, isDir) {
  const selection = ngUploadSelections[isDir ? 'dir' : 'files']; ngUploadSelections[isDir ? 'dir' : 'files'] = null;
  if (!files.length) return;
  if (!selection || !ngCanWrite(selection.target, true) || ngView !== 'main') { toast('上传目标已变化，请重新选择文件。', true); return; }
  if (ngUploadActive) { toast('反向代理文件正在上传，请稍候。', true); return; }
  const { target, sub, zipMode } = selection;
  const names = files.length <= 3 ? files.map(f => f.webkitRelativePath || f.name).join('、') : `${files.length} 个文件`;
  if (!confirm(`上传 ${names} 到 ${target.label} 的反向代理配置目录 ${target.root}${sub ? '/' + sub : ''}？\n${zipMode ? '压缩上传：打包一次传输，目标机器解压覆盖同名文件' : '保持目录结构，同名旧文件自动备份为 .bak'}`)) return;
  ngUploadActive = target; refreshNgUploadControls();
  try {
    if (zipMode) {
      const d = await zipUpload(`${target.base}/upload`, files,
        f => f.webkitRelativePath || f.name, { path: sub }, '配置目录文件夹');
      toast(`已解压 ${d.extracted} 个文件`);
    } else {
      let i = 0;
      for (const f of files) {
        i++;
        const rel = (sub ? sub + '/' : '') + (f.webkitRelativePath || f.name);
        const fd = new FormData();
        fd.append('path', rel);
        fd.append('file', f);
        await uploadWithProgress(`${target.base}/upload`, fd, `(${i}/${files.length}) ${rel}`);
      }
      toast(`已上传 ${files.length} 个文件`);
    }
    if (ngTargetIsCurrent(target) && ngView === 'main') await ngRefreshFiles();
  } catch (e) { toast('上传失败: ' + e.message, true); }
  finally { ngUploadActive = null; progHide(); refreshNgUploadControls(); }
}

document.getElementById('ngUpFiles').addEventListener('change', e => ngUploadFiles(Array.from(e.target.files), false));
document.getElementById('ngUpDir').addEventListener('change', e => ngUploadFiles(Array.from(e.target.files), true));

function ngSetupModeChanged(mode) {
  if (ngSetupBusy || ngUploadActive || ngView !== 'setup') return;
  ngSetupMode = mode;
  ngRenderSetup();
}

function ngRenderSetup() {
  ngSetupTarget = ngTarget();
  // 用 raw（未补全默认值的原始存储）回填，避免清空后被默认值重新填上
  const cfg = (ngInfo && (ngInfo.raw || ngInfo.config)) || {};
  const t = cfg.type === 'crest' ? 'crest' : 'nginx';
  const node = nodes.find(item => item.id === selId) || {};
  const configured = !!(ngInfo && ngInfo.configured), win = node.os === 'windows', installable = !!node.nginx_install;
  if (!ngSetupMode) ngSetupMode = !configured && installable ? 'install' : 'existing';
  const mode = ngSetupMode;
  const watchable = !!node.proxy_auto_restart, watchHint = watchable ? '' : '<div class="f-wide f-hint" style="color:var(--warn)">这台机器的 Agent 版本较旧，升级到 0.68.4 后才能开启自动拉起。</div>';
  const modes = `<section class="form-sec"><h3>部署方式</h3><div class="ng-modes" role="radiogroup" aria-label="部署方式">
      <label class="choice"><input type="radio" name="ng_mode" value="install" ${mode === 'install' ? 'checked' : ''} onchange="ngSetupModeChanged('install')"><span><b>上传安装包部署</b><small>机器上还没有 nginx / Crest：选安装目录和安装包，自动解压、填好路径并建好运行目录</small></span></label>
      <label class="choice"><input type="radio" name="ng_mode" value="existing" ${mode === 'existing' ? 'checked' : ''} onchange="ngSetupModeChanged('existing')"><span><b>使用机器上已有的</b><small>已经装好：查找正在运行的进程，或手工填写路径</small></span></label>
    </div></section>`;
  if (mode === 'install') {
    document.getElementById('ngBody').innerHTML = modes + `
    <section class="form-sec"><h3>安装包</h3><div class="form-grid">
      <div><label for="ngi_type">类型</label>
        <select id="ngi_type" onchange="ngInstallPlan()">
          <option value="nginx">nginx</option>
          <option value="crest">Crest（单文件，兼容 nginx 语法）</option>
        </select></div>
      <div class="f-wide"><label for="ngi_dir">安装目录 *</label><input id="ngi_dir" placeholder="${win ? 'D:\\nginx' : '/opt/nginx'}" autocomplete="off" oninput="ngInstallPlan()"><div class="f-hint">目标机器上的完整路径，不存在会自动创建</div></div>
      <div class="f-wide"><label for="ngi_file">安装包 *</label><input id="ngi_file" type="file" onchange="ngInstallPlan()"><div class="f-hint" id="ngi_file_hint"></div></div>
      <div class="f-wide chk"><input id="ngi_start" type="checkbox" checked><label for="ngi_start">部署后检测配置，通过后启动</label></div>
      <div class="f-wide chk"><input id="ngi_auto_restart" type="checkbox" ${watchable ? '' : 'disabled'}><label for="ngi_auto_restart">异常退出自动拉起（非人工停止的进程退出或机器重启后由 Agent 自动拉起）</label></div>
      ${watchHint}
      <div class="f-wide d-note" id="ngi_plan" role="status" aria-live="polite"></div>
    </div></section>
    ${installable ? '' : '<div class="d-note" style="color:var(--warn);margin:0 0 10px">这台机器的 Agent 版本较旧，不支持上传安装包部署。请先升级 Agent，或选“使用机器上已有的”。</div>'}
    <div class="form-actions"><span class="d-foot-note">文件传到目标机器后由 Agent 解压安装</span>${configured ? `<button onclick="ngRender('main')">返回</button>` : ''}<button class="primary" id="ngi_deploy" onclick="ngDeployPackage()">部署</button></div>`;
    ngInstallPlan();
  } else {
    document.getElementById('ngBody').innerHTML = modes + `
    <section class="form-sec"><h3>类型与自动读取</h3><div class="form-grid">
      <div><label for="ng_type">类型</label>
        <select id="ng_type" onchange="ngTypeChanged()">
          <option value="nginx" ${t === 'nginx' ? 'selected' : ''}>nginx</option>
          <option value="crest" ${t === 'crest' ? 'selected' : ''}>Crest（单文件，兼容 nginx 语法）</option>
        </select></div>
      <div><label>已经在运行？</label><button id="ngDiscoverBtn" type="button" onclick="ngDiscoverRunning()">查找正在运行的 ${t === 'crest' ? 'Crest' : 'nginx'}</button>
        <div class="f-hint">从运行进程读取路径填入下方，核对后保存。</div></div>
      <div id="ngDiscoverResults" class="f-wide d-note" role="status"></div>
    </div></section>
    <section class="form-sec"><h3>路径</h3><div class="form-grid">
      <div class="f-wide"><label for="ng_bin">可执行文件 *</label><input id="ng_bin" value="${esc(cfg.bin || '')}" placeholder="${win ? 'C:\\nginx\\nginx.exe' : '/app/nginx/sbin/nginx'}"><div class="f-hint">填程序文件，不能填目录</div></div>
      <div class="ng-only f-wide"><label for="ng_prefix">前缀目录 -p</label><input id="ng_prefix" value="${esc(cfg.prefix || '')}"><div class="f-hint">可留空，使用程序默认值</div></div>
      <div class="ng-only f-wide"><label for="ng_conf">配置目录</label><input id="ng_conf" value="${esc(cfg.conf_dir || '')}"><div class="f-hint">留空自动：Windows 取 前缀\\conf，Linux 取 /etc/nginx</div></div>
      <div class="ng-only f-wide"><label for="ng_conf_file">配置文件 -c</label><input id="ng_conf_file" value="${esc(t === 'nginx' ? cfg.conf_file || '' : '')}"><div class="f-hint">留空使用 nginx 默认配置</div></div>
      <div class="cr-only f-wide"><label for="ng_file">配置文件</label><input id="ng_file" value="${esc(cfg.conf_file || '')}"><div class="f-hint">crest.yml 或 nginx 语法 .conf；留空取程序目录下的 crest.yml</div></div>
      <div class="cr-only f-wide"><label for="ng_console_url">Crest 管理页面完整 URL</label><input id="ng_console_url" type="password" autocomplete="off" placeholder="http://127.0.0.1:8899/ui?token=…"><div class="f-hint">含 /ui 和 token，独立于业务端口；已保存的 token 不会回显，留空保持（${ngInfo && ngInfo.console_configured ? '已配置' : '未配置'}）</div></div>
      <div class="cr-only f-wide chk"><input id="ng_clear_console_url" type="checkbox"><label for="ng_clear_console_url">清除已保存的 Crest 管理页面 URL</label></div>
    </div></section>
    <section class="form-sec"><h3>运行守护</h3><div class="form-grid">
      <div class="f-wide chk"><input id="ng_auto_restart" type="checkbox" ${cfg.auto_restart ? 'checked' : ''} ${watchable ? '' : 'disabled'}><label for="ng_auto_restart">异常退出自动拉起（非人工停止的进程退出或机器重启后由 Agent 自动拉起）</label></div>
      ${watchHint || '<div class="f-wide f-hint">在页面上点“停止”后暂停守护，点“启动”后恢复。</div>'}
    </div></section>
    <details class="form-sec"><summary>上传程序文件<small>更新已有程序时用；全新部署请选上方“上传安装包部署”</small></summary>
      <div class="d-note">先填好路径并<b>保存</b>，再上传；文件会放到可执行文件所在目录${configured ? '' : '（当前尚未保存配置）'}。程序正在运行时请先停止。</div>
      <div class="responsive-toolbar" style="margin-bottom:10px">
        <button ${configured ? '' : 'disabled'} onclick="pickNgBin(false)">上传程序文件（crest.exe 等单文件）</button>
        <button ${configured ? '' : 'disabled'} onclick="pickNgBin(true)">上传整个程序文件夹（nginx 目录等）</button>
        ${upModeSel()}</div></details>
    <div class="form-actions"><span class="d-foot-note">保存到该机器的 Agent 配置</span>${configured ? `<button onclick="ngRender('main')">返回</button>` : ''}<button class="primary" onclick="ngSaveSetup()">保存</button></div>`;
    ngTypeChanged();
  }
  const disabled = !ngCanWrite(ngSetupTarget) || ngSetupBusy || !!ngUploadActive;
  document.querySelectorAll('#ngBody input,#ngBody select,#ngBody button').forEach(input => {
    if (input.getAttribute('onclick') !== "ngRender('main')" && input.name !== 'ng_mode') input.disabled = input.disabled || disabled;
  });
  const deploy = document.getElementById('ngi_deploy');
  if (deploy && !installable) deploy.disabled = true;
}

// The install directory as the target machine writes paths, or '' when it is
// not a full path there.
function ngInstallDir() {
  const node = nodes.find(item => item.id === selId) || {}, win = node.os === 'windows';
  const dir = (document.getElementById('ngi_dir')?.value || '').trim();
  if (win) {
    const clean = dir.replace(/\//g, '\\').replace(/\\+$/, '');
    return /^[A-Za-z]:\\[^\\]/.test(clean) ? clean : '';
  }
  const clean = dir.replace(/\/+$/, '');
  return /^\/[^/]/.test(clean) ? clean : '';
}

// Shows what the deploy will set, and which package fits.
function ngInstallPlan() {
  const plan = document.getElementById('ngi_plan'), hint = document.getElementById('ngi_file_hint');
  if (!plan || !hint) return;
  const node = nodes.find(item => item.id === selId) || {}, win = node.os === 'windows', sep = win ? '\\' : '/', exe = win ? '.exe' : '';
  const type = document.getElementById('ngi_type').value, dir = ngInstallDir();
  hint.textContent = type === 'crest' ? `crest${exe} 程序文件，或包含它的 zip`
    : win ? 'nginx 官方 Windows 版 zip，如 nginx-1.26.2.zip（nginx.org 下载）；外层的 nginx-版本号 文件夹会自动去掉'
    : '包含 nginx 程序的 zip（程序在包的最外层，或在唯一的那个文件夹里）。Linux 上一般用系统软件包安装 nginx，装好后选“使用机器上已有的”。';
  const raw = (document.getElementById('ngi_dir').value || '').trim();
  const cfg = (ngInfo && ngInfo.config) || {};
  const replace = ngInfo && ngInfo.configured ? `<div style="color:var(--warn)">会替换当前的反向代理设置（程序：${esc(cfg.bin || '')}）。</div>` : '';
  if (!dir) { plan.innerHTML = (raw ? `<span style="color:var(--bad)">请填写完整路径，如 ${win ? 'D:\\nginx' : '/opt/nginx'}，不能是磁盘根目录。</span>` : '') + replace; return; }
  plan.innerHTML = (type === 'crest'
    ? `将设置：程序 <code>${esc(dir + sep + 'crest' + exe)}</code> · 配置文件 <code>${esc(dir + sep + 'crest.yml')}</code>`
    : `将设置：程序 <code>${esc(dir + sep + 'nginx' + exe)}</code> · 前缀 <code>${esc(dir)}</code> · 配置目录 <code>${esc(dir + sep + 'conf')}</code>；缺少的 logs、temp 目录会自动建好`) + replace;
}

// Uploads the package for the Agent to install, then, if asked, checks the
// configuration and starts the proxy. A directory that already has files is
// written into only after the user confirms.
async function ngDeployPackage(overwrite = false, chosen = null) {
  const target = ngSetupTarget;
  if (!ngCanWrite(target, true) || ngView !== 'setup' || ngSetupBusy || ngUploadActive) return;
  const node = nodes.find(item => item.id === target.node) || {};
  if (!node.nginx_install) { toast('这台机器的 Agent 版本较旧，请先升级 Agent。', true); return; }
  const type = document.getElementById('ngi_type').value, dir = ngInstallDir(), file = chosen || document.getElementById('ngi_file').files[0];
  const start = document.getElementById('ngi_start').checked;
  if (!dir) { toast('请填写完整的安装目录，如 ' + (node.os === 'windows' ? 'D:\\nginx' : '/opt/nginx'), true); document.getElementById('ngi_dir').focus(); return; }
  if (!file) { toast('请选择安装包', true); return; }
  const zip = /\.zip$/i.test(file.name);
  if (!overwrite && !confirm(`在 ${target.label} 上把 ${file.name} 部署到 ${dir}？${ngInfo && ngInfo.configured ? '\n会替换当前的反向代理设置。' : ''}${start ? '\n部署后检测配置，通过后启动。' : ''}`)) return;
  ngSetupBusy = true; refreshNgUploadControls();
  let deployed = null;
  try {
    const fd = new FormData();
    fd.append('dest', 'install'); fd.append('path', dir); fd.append('proxy_type', type);
    if (zip) fd.append('extract', '1');
    if (overwrite) fd.append('overwrite', '1');
    if (document.getElementById('ngi_auto_restart')?.checked) fd.append('auto_restart', '1');
    fd.append('file', file);
    const res = await uploadWithProgress(`${target.base}/upload`, fd, '部署 ' + file.name);
    if (res && res.result === 'not_empty') {
      progHide(); ngSetupBusy = false; refreshNgUploadControls();
      if (confirm(`安装目录 ${res.path} 里已有 ${res.entries} 个文件或文件夹。\n继续会用安装包里的文件覆盖同名文件，包括 conf 里的配置文件；安装包里没有的文件保留。\n程序正在运行时请先停止。确定覆盖？`)) await ngDeployPackage(true, file);
      return;
    }
    if (!res || res.result !== 'installed') throw new Error('Agent 没有完成安装，请升级 Agent 后重试');
    deployed = res;
  } catch (e) { toast('部署失败：' + e.message, true); }
  finally { if (ngSetupBusy) { ngSetupBusy = false; progHide(); refreshNgUploadControls(); } }
  if (!deployed) return;
  const created = deployed.created_dirs || [];
  let out = `已部署到 ${dir}：${deployed.installed}${created.length ? '\n已创建目录：' + created.join('、') : ''}${deployed.dirs_error ? '\n' + deployed.dirs_error : ''}`;
  if (start) {
    try {
      const test = await api('POST', `${target.base}/exec`, { op: 'test' });
      out += `\n\n$ ${test.command}\n${test.output || ''}\n${test.ok ? '[OK]' : '[失败] ' + (test.error || '')}`;
      if (test.ok) {
        const run = await api('POST', `${target.base}/exec`, { op: 'start' });
        out += `\n\n$ ${run.command}\n${run.output || ''}\n${run.ok ? '[OK]' : '[失败] ' + (run.error || '')}`;
      } else out += '\n配置检测没有通过，没有启动。请修改配置后再检测、启动。';
    } catch (e) { out += '\n\n执行失败: ' + e.message; }
  }
  toast(`${target.label}：${type === 'crest' ? 'Crest' : 'nginx'} 已部署`);
  if (selId !== target.node || !document.getElementById('ngDrawer').classList.contains('open')) return;
  ngOut = out; ngView = 'main'; ngViewEpoch++; ngSetupMode = null;
  await loadNginx();
  if (selId === target.node) loadNgRow();
}

async function ngDiscoverRunning() {
  const target = ngSetupTarget, session = ngSession;
  if (!ngCanWrite(target, true) || ngView !== 'setup' || ngSetupBusy) return;
  const button = document.getElementById('ngDiscoverBtn'), result = document.getElementById('ngDiscoverResults');
  const type = document.getElementById('ng_type').value;
  if (type === 'crest' && !nodes.find(node => node.id === target.node)?.crest_discovery) { result.textContent = '目标 Agent 尚不支持自动查找 Crest，请升级 Agent 后重试。'; return; }
  button.disabled = true; result.textContent = '正在读取该机器的运行进程…';
  try {
    const data = await api('GET', target.base + '/discover');
    if (session !== ngSession || !ngTargetIsCurrent(target) || ngView !== 'setup' || result !== document.getElementById('ngDiscoverResults') || type !== document.getElementById('ng_type').value) return;
    const found = Array.isArray(data.processes) ? data.processes.filter(p => Number.isSafeInteger(p.pid) && p.pid > 0 && typeof p.bin === 'string' && p.bin && (p.type || 'nginx') === type) : [];
    result.innerHTML = found.length ? found.map((p, i) => `<div class="responsive-toolbar" style="margin:5px 0"><button type="button" data-ng-discovery="${i}" onclick="ngUseDiscovered(this)">选择</button><span>PID ${p.pid} · ${esc(p.bin)}${p.conf_file ? ' · ' + esc(p.conf_file) : ''}</span></div>`).join('') : `未发现正在运行的 ${type === 'crest' ? 'Crest' : 'nginx'}；未启动的安装不会列出。`;
    result._candidates = found;
  } catch (e) {
    if (session === ngSession && result === document.getElementById('ngDiscoverResults')) result.textContent = '查找失败：' + e.message;
  } finally {
    if (button === document.getElementById('ngDiscoverBtn')) button.disabled = false;
  }
}

function ngUseDiscovered(button) {
  if (!ngCanWrite(ngSetupTarget, true) || ngView !== 'setup') return;
  const box = document.getElementById('ngDiscoverResults');
  const p = box && box._candidates && box._candidates[Number(button.dataset.ngDiscovery)];
  if (!p) return;
  const type = p.type || 'nginx';
  if (type !== document.getElementById('ng_type').value) { toast('反向代理类型已变化，请重新查找运行进程。', true); return; }
  document.getElementById('ng_bin').value = p.bin;
  if (type === 'crest') document.getElementById('ng_file').value = p.conf_file || '';
  else { document.getElementById('ng_prefix').value = p.prefix || ''; document.getElementById('ng_conf').value = p.conf_dir || ''; document.getElementById('ng_conf_file').value = p.conf_file || ''; }
  box.textContent = `已从运行中的 ${type === 'crest' ? 'Crest' : 'nginx'}（PID ${p.pid}）填入程序路径${p.conf_file ? '和配置文件' : ''}；请核对后点击“保存”。${type === 'crest' && !p.conf_file ? ' 未能从进程确认 -c 配置文件，请手动填写实际配置路径。' : ''}`;
}

function pickNgBin(dir) {
  const target = ngTarget();
  if (!ngCanWrite(target, true) || ngView !== 'setup' || !ngInfo.configured) return;
  if (ngUploadActive || ngSetupBusy) { toast('反向代理操作正在进行，请稍候。', true); return; }
  ngUploadSelections[dir ? 'binDir' : 'binFiles'] = { target, zipMode: dir && upMode() === 'zip' };
  const el = document.getElementById(dir ? 'ngBinDir' : 'ngBinFile');
  el.value = '';
  el.click();
}

// 程序文件上传：单文件放到 bin 目录；文件夹去掉最外层目录名后铺进 bin 目录
async function ngUploadBin(files, isDir) {
  const selection = ngUploadSelections[isDir ? 'binDir' : 'binFiles']; ngUploadSelections[isDir ? 'binDir' : 'binFiles'] = null;
  if (!files.length) return;
  if (!selection || !ngCanWrite(selection.target, true) || ngView !== 'setup') { toast('上传目标已变化，请重新选择程序文件。', true); return; }
  if (ngUploadActive || ngSetupBusy) { toast('反向代理操作正在进行，请稍候。', true); return; }
  const { target, zipMode } = selection;
  const total = files.reduce((a, f) => a + f.size, 0);
  if (!confirm(`上传 ${files.length} 个文件（共 ${(total / 1048576).toFixed(1)} MB）到 ${target.label} 的程序目录？\n若程序正在运行请先停止再上传覆盖。${zipMode ? '\n压缩上传：打包一次传输，目标机器解压。' : ''}`)) return;
  ngUploadActive = target;
  refreshNgUploadControls();
  try {
    if (zipMode) {
      const d = await zipUpload(`${target.base}/upload`, files, stripTopRel,
        { path: '', dest: 'bin' }, '程序文件夹');
      toast(`已解压 ${d.extracted} 个文件`);
    } else {
      let i = 0;
      for (const f of files) {
        i++;
        const rel = isDir ? stripTopRel(f) : f.name;
        const fd = new FormData();
        fd.append('path', rel);
        fd.append('dest', 'bin');
        fd.append('file', f);
        await uploadWithProgress(`${target.base}/upload`, fd, `(${i}/${files.length}) ${rel}`);
      }
      toast(`程序文件已上传（${files.length} 个）`);
    }
    if (ngTargetIsCurrent(target)) { await loadNginx(); if (ngTargetIsCurrent(target)) ngRender('setup'); }
  } catch (e) { toast('上传失败: ' + e.message, true); }
  finally { ngUploadActive = null; progHide(); refreshNgUploadControls(); }
}

document.getElementById('ngBinFile').addEventListener('change', e => ngUploadBin(Array.from(e.target.files), false));
document.getElementById('ngBinDir').addEventListener('change', e => ngUploadBin(Array.from(e.target.files), true));
document.getElementById('webUpFiles').addEventListener('change', e => webUploadFiles(Array.from(e.target.files), false));
document.getElementById('webUpDir').addEventListener('change', e => webUploadFiles(Array.from(e.target.files), true));

function ngTypeChanged() {
  const isCrest = document.getElementById('ng_type').value === 'crest';
  document.querySelectorAll('.ng-only').forEach(e => e.style.display = isCrest ? 'none' : '');
  document.querySelectorAll('.cr-only').forEach(e => e.style.display = isCrest ? '' : 'none');
  const button = document.getElementById('ngDiscoverBtn');
  if (button) button.textContent = '查找正在运行的 ' + (isCrest ? 'Crest' : 'nginx');
  const result = document.getElementById('ngDiscoverResults');
  if (result) { result.textContent = ''; result._candidates = []; }
}

async function ngSaveSetup() {
  const target = ngSetupTarget;
  if (!ngCanWrite(target, true) || ngView !== 'setup' || ngSetupBusy || ngUploadActive) return;
  if (/[\\/]$/.test(v('ng_bin'))) { toast('可执行文件请填写具体程序路径，不能填写安装目录（如 /app/nginx/）。', true); document.getElementById('ng_bin').focus(); return; }
  ngSetupBusy = true;
  refreshNgUploadControls();
  try {
    const wantType = document.getElementById('ng_type').value;
    const isCrest = wantType === 'crest', autoRestart = !!document.getElementById('ng_auto_restart')?.checked;
    // 只提交当前类型可见的字段，避免隐藏输入框残留另一类型的旧值
    const res = await api('PUT', target.base, {
      type: wantType,
      bin: v('ng_bin'),
      prefix: isCrest ? '' : v('ng_prefix'),
      conf_dir: isCrest ? '' : v('ng_conf'),
      conf_file: isCrest ? v('ng_file') : v('ng_conf_file'),
      console_url: isCrest ? v('ng_console_url') : '',
      clear_console_url: isCrest && document.getElementById('ng_clear_console_url').checked,
      auto_restart: autoRestart,
    });
    if (res && res.config && res.config.type && res.config.type !== wantType) {
      toast('目标机器 agent 版本过旧，类型未能保存——请更新该机器的 jarpilot-agent', true);
      return;
    }
    if (isCrest && v('ng_console_url') && !res?.console_configured) {
      toast('目标 Agent 未保存 Crest 管理页面 URL，请升级 Agent 后重试', true);
      return;
    }
    if (autoRestart && !res?.config?.auto_restart) {
      toast('目标机器 Agent 版本过旧，其他设置已保存，“异常退出自动拉起”未能开启；请升级到 0.68.4 后重试', true);
      return;
    }
    toast(target.label + '：已保存反向代理设置');
    if (ngTargetIsCurrent(target)) { ngView = 'main'; ngViewEpoch++; ngOut = ''; await loadNginx(); if (selId === target.node) loadNgRow(); }
  } catch (e) { toast('保存失败: ' + e.message, true); }
  finally { ngSetupBusy = false; refreshNgUploadControls(); }
}

async function ngExec(op) {
  const target = ngTarget(), epoch = ngViewEpoch;
  if (!ngCanWrite(target, true) || ngView !== 'main') return;
  ngOut = '执行中…'; ngRender();
  try {
    const d = await api('POST', `${target.base}/exec`, { op });
    if (!ngTargetIsCurrent(target) || epoch !== ngViewEpoch || ngView !== 'main') return;
    ngOut = `$ ${d.command}\n${d.output || ''}\n${d.ok ? '[OK]' : '[失败] ' + (d.error || '')}`;
  } catch (e) { if (ngTargetIsCurrent(target) && epoch === ngViewEpoch) ngOut = '执行失败: ' + e.message; }
  if (ngTargetIsCurrent(target) && epoch === ngViewEpoch) ngRender();
}

async function ngReload() {
  const target = ngTarget();
  if (!ngCanWrite(target, true)) return;
  if (!confirm(`确认重载 ${target.label} 的反向代理？\n建议先"检测配置"通过后再重载。`)) return;
  await ngExec('reload');
}

async function ngDelFile(path) {
  const target = ngTarget(), file = ngTreeEntry(target, path);
  if (!ngCanWrite(target, true) || ngView !== 'main' || !file || file.is_dir || file.is_link) return;
  if (!confirm(`删除 ${target.label} 的反向代理配置文件 ${target.root}/${path}？此操作不可恢复。`)) return;
  try {
    await api('POST', `${target.base}/delete`, { path });
    toast(`${target.label}：已删除 ${path}`);
    if (ngTargetIsCurrent(target) && ngView === 'main') {
      removeTreeEntry(ngTreeState(target), path);
      renderNgFileTree(target);
    }
  } catch (e) { toast('删除失败: ' + e.message, true); }
}

async function ngEdit(path) {
  const target = ngTarget(), file = ngTreeEntry(target, path);
  if (!ngCanWrite(target, true) || ngView !== 'main' || !file || file.is_dir || file.is_link || !file.editable) return;
  const ticket = ++ngReadTicket;
  ngView = 'loading-edit'; ngViewEpoch++; ngEditContext = null;
  document.getElementById('ngBody').innerHTML = '<div class="d-note">正在读取 ' + esc(path) + '…</div><button onclick="ngRender(\'main\')">返回</button>';
  try {
    const d = await api('POST', `${target.base}/read`, { path });
    if (ticket !== ngReadTicket || !ngTargetIsCurrent(target) || ngView !== 'loading-edit') return;
    ngView = 'edit';
    ngEditPath = path;
    document.getElementById('ngBody').innerHTML = `
      <div class="responsive-toolbar" style="justify-content:space-between;margin-bottom:8px">
        <strong style="font-size:13px">${esc(path)}</strong>
        <span>
          <button class="primary" data-ng-edit-action onclick="ngSaveFile()">保存</button>
          <button data-ng-edit-action onclick="ngEditExec('test')">检测</button>
          <button data-ng-edit-action onclick="ngSaveTestReload()">保存并重载</button>
          <button onclick="ngRender('main')">返回</button>
        </span>
      </div>
      <div id="ngEd"></div>
      <div class="output-panel" style="margin-top:8px"><button id="ngEditCopy" class="output-copy" type="button" title="复制输出" aria-label="复制输出" onclick="copyOutputText(this)" hidden>⧉</button><pre id="ngEditOut" class="output-content" data-copy-source>保存后旧文件备份为 .bak；建议"检测"通过后再"保存并重载"</pre></div>`;
    initCodeEditor('ngEd', d.content, edMode(path));
    ngEditContext = { target, path, editor: document.getElementById('ngEd'), busy: false };
  } catch (e) { if (ticket === ngReadTicket && ngTargetIsCurrent(target)) { ngView = 'main'; ngOut = '读取失败: ' + e.message; ngRender(); toast(ngOut, true); } }
}

function ngEditIsCurrent(context) { return !!(context && context === ngEditContext && ngTargetIsCurrent(context.target) && ngView === 'edit' && document.getElementById('ngEd') === context.editor); }

function ngEditSetBusy(context, busy) {
  context.busy = busy;
  if (!ngEditIsCurrent(context)) return;
  document.querySelectorAll('[data-ng-edit-action]').forEach(button => { button.disabled = busy || !ngCanWrite(context.target); });
  document.getElementById('ngEd_t').readOnly = busy || !ngCanWrite(context.target);
}

function ngEditOutput(context, message, ok) {
  if (!ngEditIsCurrent(context)) return;
  const out = document.getElementById('ngEditOut'); out.textContent = message; out.style.color = ok === undefined ? '' : ok ? 'var(--ok)' : 'var(--bad)';
  document.getElementById('ngEditCopy').hidden = !message || message.endsWith('…');
}

async function ngSaveFile() {
  const context = ngEditContext;
  if (!ngEditIsCurrent(context) || !ngCanWrite(context.target, true) || context.busy) return false;
  const content = editorValue('ngEd'); ngEditSetBusy(context, true);
  try {
    await api('POST', `${context.target.base}/write`, { path: context.path, content });
    toast(context.target.label + '：已保存（旧文件已备份 .bak），检测配置通过后重载生效');
    return true;
  } catch (e) { toast('保存失败: ' + e.message, true); return false; }
  finally { ngEditSetBusy(context, false); }
}

// 编辑视图内执行 nginx 动作，结果写到 ngEditOut，不重绘（避免退出编辑）
async function ngEditExec(op) {
  const context = ngEditContext;
  if (!ngEditIsCurrent(context) || !ngCanWrite(context.target, true) || context.busy) return;
  ngEditSetBusy(context, true); ngEditOutput(context, '执行中…');
  try {
    const d = await api('POST', `${context.target.base}/exec`, { op });
    ngEditOutput(context, (d.output || d.error || '') + (d.ok ? ' [OK]' : ' [失败]'), d.ok);
  } catch (e) { ngEditOutput(context, e.message, false); }
  finally { ngEditSetBusy(context, false); }
}

// 保存 → 检测 → 通过才重载（编辑视图内一键完成，不用返回列表）
async function ngSaveTestReload() {
  const context = ngEditContext;
  if (!ngEditIsCurrent(context) || !ngCanWrite(context.target, true) || context.busy) return;
  const content = editorValue('ngEd'); ngEditSetBusy(context, true);
  try {
    await api('POST', `${context.target.base}/write`, { path: context.path, content });
    if (!ngEditIsCurrent(context) || !ngCanWrite(context.target)) { toast(context.target.label + '：配置已保存，编辑目标已变化，未继续检测或重载。'); return; }
    ngEditOutput(context, '正在检测配置…');
    const t = await api('POST', `${context.target.base}/exec`, { op: 'test' });
    if (!ngEditIsCurrent(context) || !ngCanWrite(context.target)) { toast(context.target.label + '：编辑目标已变化，未继续重载。'); return; }
    if (!t.ok) {
      ngEditOutput(context, '检测未通过，已保存但未重载：\n' + (t.output || t.error || ''), false);
      toast('配置检测未通过，未重载', true);
      return;
    }
    if (!confirm(`配置检测通过，确认重载 ${context.target.label} 的反向代理使其生效？\n${context.target.root}/${context.path}`)) { ngEditOutput(context, '检测通过，未重载'); return; }
    const r = await api('POST', `${context.target.base}/exec`, { op: 'reload' });
    ngEditOutput(context, (r.ok ? '已重载生效：\n' : '重载失败：\n') + (r.output || r.error || ''), r.ok);
    toast(r.ok ? '已保存并重载生效' : '重载失败', !r.ok);
  } catch (e) {
    ngEditOutput(context, e.message, false);
    toast(e.message, true);
  }
  finally { ngEditSetBusy(context, false); }
}

async function restartFromDrawer() {
  const name = updSvc || logSvc;
  if (name) act(name, 'restart');
}
