// ---- 窄屏节点导航与抽屉 ----
function toggleSidebar(open) {
  const sidebar = document.getElementById('nodeSidebar');
  const button = document.getElementById('sidebarToggle');
  const expanded = window.innerWidth <= 768 && (open === undefined ? !document.body.classList.contains('sidebar-open') : !!open);
  document.body.classList.toggle('sidebar-open', expanded);
  button.setAttribute('aria-expanded', String(expanded));
  if (!expanded && sidebar.contains(document.activeElement)) button.focus();
}

document.getElementById('nodeList').addEventListener('click', event => {
  if (window.innerWidth <= 768 && event.target.closest('.node')) toggleSidebar(false);
});
document.addEventListener('keydown', event => {
  if (event.key === 'Escape' && document.body.classList.contains('sidebar-open')) toggleSidebar(false);
});

// The width dragged to is shared by the drawers. The list of all machines has
// many columns: it starts wider and remembers its own width.
const drawerOwnWidths = { machinesDrawer: 1160 };
function drawerWidthKey(id) { return drawerOwnWidths[id] ? 'jp_drawer_w_' + id : 'jp_drawer_w'; }
function drawerWidth(id) {
  try { return parseInt(localStorage.getItem(drawerWidthKey(id)), 10) || drawerOwnWidths[id] || 0; } catch (e) { return drawerOwnWidths[id] || 0; }
}

function clampDrawerWidth(width) {
  const viewport = document.documentElement.clientWidth || window.innerWidth;
  const maximum = viewport <= 480 ? viewport : Math.floor(viewport * 0.94);
  const minimum = Math.min(380, maximum);
  return Math.max(minimum, Math.min(maximum, Number.isFinite(width) && width > 0 ? width : 680));
}

function fitDrawersToViewport() {
  document.querySelectorAll('.drawer').forEach(drawer => { drawer.style.width = clampDrawerWidth(drawerWidth(drawer.id)) + 'px'; });
  if (window.innerWidth > 768) toggleSidebar(false);
}

window.addEventListener('resize', fitDrawersToViewport);

let machineEnvState = null;
let systemTimeState = null;
let machineWebState = null;
function machineWebEndpoint(state = machineWebState) { return '/api/nodes/' + encodeURIComponent(state.node) + '/web-proxy'; }
function machineWebUnavailable(node) {
  if (!node?.online) return '目标 Agent 已离线，请恢复连接后重试。';
  if (!node.machine_web_proxy) return '目标 Agent 尚不支持网页代理，请先升级 Agent。';
  if (!node.encrypted_control) return '目标 Agent 的控制通道未启用应用层加密，网页代理暂不可用；请检查连接方式并重新连接。';
  return '';
}
async function openMachineWebDrawer() {
  const node = nodes.find(item => item.id === selId);
  if (!canMachineWeb() || !node) { toast('当前账号无权使用机器网页代理，或目标机器已变化。', true); return; }
  machineWebState = { node:node.id };
  document.getElementById('machineWebTitle').textContent = '机器网页代理 · ' + (node.label || node.name);
  const reason = machineWebUnavailable(node);
  document.getElementById('machineWebMessage').textContent = reason;
  document.getElementById('machineWebOpenButton').disabled = !!reason;
  document.getElementById('machineWebList').innerHTML = '';
  openDrawer('machineWebDrawer');
  if (!reason) await machineWebRefresh();
}
async function machineWebRefresh() {
  const state = machineWebState;
  if (!state) return;
  try {
    const data = await api('GET', machineWebEndpoint(state));
    if (machineWebState !== state) return;
    const items = data.proxies || [];
    document.getElementById('machineWebList').innerHTML = items.length ? `<div class="table-scroll"><table><thead><tr><th>Agent 页面</th><th>控制端端口</th><th>连接</th><th>自动关闭</th><th>操作</th></tr></thead><tbody>${items.map(item => `<tr><td>${esc(item.host)}:${item.port}${esc(item.path || '/')}</td><td>${item.proxy_port}</td><td>${item.clients || 0}/64 个连接${item.idle_at ? ' · 无连接至 ' + esc(new Date(item.idle_at).toLocaleString()) : ''}</td><td>${esc(new Date(item.expires_at).toLocaleString())}</td><td><button data-host="${esc(item.host)}" data-port="${item.port}" data-path="${esc(item.path || '/')}" onclick="machineWebReopen(this.dataset.host,Number(this.dataset.port),this.dataset.path)">打开</button><button class="danger" data-host="${esc(item.host)}" data-port="${item.port}" onclick="machineWebClose(this.dataset.host,Number(this.dataset.port))">关闭代理</button></td></tr>`).join('')}</tbody></table></div>` : '<div class="d-note">当前机器没有开启的网页代理。</div>';
  } catch (error) { if (machineWebState === state) document.getElementById('machineWebMessage').textContent = '读取代理失败：' + error.message; }
}
async function machineWebOpen(host, port, path) {
  const state = machineWebState;
  if (!state) return;
  const reason = machineWebUnavailable(nodes.find(item => item.id === state.node));
  if (reason) { document.getElementById('machineWebMessage').textContent = reason; document.getElementById('machineWebOpenButton').disabled = true; toast(reason, true); return; }
  host = host || document.getElementById('machineWebHost').value.trim();
  port = port || Number(document.getElementById('machineWebPort').value);
  path = path || document.getElementById('machineWebPath').value.trim() || '/';
  if (!host || !Number.isInteger(port) || port < 1 || port > 65535 || !path.startsWith('/') || path.startsWith('//')) { toast('请输入本机 IP、有效端口和以 / 开始的路径。', true); return; }
  const opened = window.open('about:blank', '_blank');
  if (!opened) { toast('浏览器阻止了新窗口，请允许 JarPilot 打开弹窗后重试。', true); return; }
  document.getElementById('machineWebMessage').textContent = '正在连接 Agent 本机网页…';
  try {
    const result = await api('POST', machineWebEndpoint(state), { host, port, path });
    navigateToServiceConsole(opened, result);
    if (machineWebState === state) { document.getElementById('machineWebMessage').textContent = '页面已打开；无连接 10 分钟或运行满 2 小时自动关闭。'; await machineWebRefresh(); }
  } catch (error) { opened.close(); if (machineWebState === state) document.getElementById('machineWebMessage').textContent = '打开失败：' + error.message; toast('网页代理失败：' + error.message, true); }
}
function machineWebReopen(host, port, path) { return machineWebOpen(host, port, path || '/'); }
async function machineWebClose(host, port) {
  const state = machineWebState;
  if (!state) return;
  try { await api('POST', machineWebEndpoint(state) + '/close', { host, port }); toast('网页代理已关闭'); await machineWebRefresh(); }
  catch (error) { toast('关闭代理失败：' + error.message, true); }
}

let machineFilesState = null;
function machineFilesEndpoint(state = machineFilesState) { return '/api/nodes/' + encodeURIComponent(state.node) + '/machine-files'; }
function machineFilesJoin(dir, name, win) { return dir + (dir.endsWith(win ? '\\' : '/') ? '' : win ? '\\' : '/') + name; }
function machineFilesParent(path, win) {
  const sep = win ? '\\' : '/';
  const clean = win ? path.replace(/\//g, '\\') : path;
  const trimmed = clean.replace(win ? /\\+$/ : /\/+$/, '');
  const index = trimmed.lastIndexOf(sep);
  if (index < 0) return path;
  if (win && index === 2 && /^[A-Za-z]:/.test(trimmed)) return trimmed.slice(0, 3);
  return index === 0 ? sep : trimmed.slice(0, index);
}
async function openMachineFiles() {
  const node = nodes.find(item => item.id === selId);
  if (!canMachineFiles() || !node || !node.online || !node.machine_files) { toast('请先升级并连接目标 Agent。', true); return; }
  const root = node.data_dir || (node.os === 'windows' ? 'C:\\' : '/');
  machineFilesState = { node:node.id, win:node.os === 'windows', advanced:!!node.machine_file_advanced, root, dirs:new Map(), expanded:new Set([root]), editing:null, uploadTarget:root, current:root };
  document.getElementById('machineFilesTitle').textContent = '机器文件 · ' + (node.label || node.name);
  document.getElementById('machineFilesPath').value = root;
  document.getElementById('machineFilesEditor').hidden = true;
  document.getElementById('machineFilesMessage').textContent = '';
  openDrawer('machineFilesDrawer');
  await machineFilesLoad(root);
}
// Machine files use absolute OS paths and the POST machine-files API, and list
// entries by leaf name. Each directory loads on its own through the shared
// tree loader, so expanding a folder while another loads is never dropped.
const machineFileTree = {
  state: target => target,
  current: target => machineFilesState === target,
  active: target => machineFilesState === target,
  render: () => machineFilesRender(),
  fetchPage: (target, path, offset) => api('POST', machineFilesEndpoint(target), { op:'list', path, offset }),
  acceptPage(directory, data, path, more) {
    directory.entries = (more ? directory.entries : []).concat(Array.isArray(data?.files) ? data.files : []);
    directory.loaded = true; directory.error = null;
    directory.limited = !!data?.more; directory.next = Number(data?.next_offset) || 0;
  },
};
async function machineFilesLoad(path, append = false) {
  const state = machineFilesState;
  if (!state || treeDirectory(state, path).busy) return;
  const message = document.getElementById('machineFilesMessage');
  message.textContent = '正在读取 ' + path + ' …';
  await loadTreeDirectory(machineFileTree, state, path, append);
  if (machineFilesState !== state) return;
  const directory = treeDirectory(state, path);
  message.textContent = directory.error ? '读取失败：' + directory.error : directory.entries.length + ' 项' + (directory.limited ? ' · 可继续加载' : '');
}
function machineFilesRows(path, depth = 0) {
  const state = machineFilesState, listing = state.dirs.get(path);
  const failed = listing?.error ? `<div class="d-note" style="padding:8px 10px;overflow-wrap:anywhere">读取失败：${esc(listing.error)} <button data-machine-path="${esc(path)}" onclick="machineFilesLoad(this.dataset.machinePath)">重试</button></div>` : '';
  if (!listing?.loaded) return failed || `<div class="d-note" style="padding:8px 10px">正在读取目录…</div>`;
  const rows = listing.entries.map(file => {
    const absolute = machineFilesJoin(path, file.name, state.win), directory = file.is_dir && !file.is_link, expanded = state.expanded.has(absolute);
    const common = `data-machine-path="${esc(absolute)}"`;
    const label = directory ? '📁' : file.is_link ? '🔗' : '📄';
    // Folders expand from the arrow (or the name) left of the icon; viewable
    // text files open on a name click. Other entries keep an empty arrow
    // column so names line up.
    const caret = `<span class="mf-caret" aria-hidden="true">${directory ? (expanded ? '▾' : '▸') : ''}</span>`, text = `<span class="mf-label" title="${esc(file.name)}">${label} ${esc(file.name)}</span>`;
    // Every action is in the right-click menu (long press on touch screens);
    // a name that opens nothing still takes focus so Shift+F10 reaches it.
    const name = directory
      ? `<button type="button" class="mf-name" ${common} data-machine-parent="${esc(path)}" aria-expanded="${expanded}" title="${expanded ? '收起' : '展开'}" onclick="machineFilesToggle(this.dataset.machinePath,this.dataset.machineParent)">${caret}${text}</button>`
      : file.is_regular && file.editable
        ? `<button type="button" class="mf-name" ${common} title="查看文件" onclick="machineFilesView(this.dataset.machinePath)">${caret}${text}</button>`
        : `<span class="mf-name" ${common} tabindex="0" ${file.is_regular ? 'title="仅支持查看 1 MB 以内的文本文件"' : ''}>${caret}${text}</span>`;
    const kind = directory ? 'dir' : file.is_regular ? 'file' : 'other';
    return `<div role="treeitem" aria-expanded="${directory ? expanded : 'false'}">
      <div class="mf-row" data-mf-kind="${kind}" data-mf-path="${esc(absolute)}" data-mf-parent="${esc(path)}" data-mf-name="${esc(file.name)}" data-mf-editable="${file.editable ? 1 : 0}">
        ${name}
        <small class="mf-meta">${directory ? '' : fmtSize(file.size || 0)} ${esc(file.mod_time || '')}</small>
      </div>${directory && expanded ? machineFilesRows(absolute, depth + 1) : ''}</div>`;
  }).join('');
  return rows + failed + (listing.limited && !listing.error ? `<button data-machine-path="${esc(path)}" onclick="machineFilesLoad(this.dataset.machinePath,true)" ${listing.busy ? 'disabled' : ''}>加载更多</button>` : '');
}
// ---- 右键菜单：替换浏览器自带菜单，列出该行的全部操作和“新建文件夹” ----
let machineFilesMenuRuns = [], machineFilesMenuReturn = null;
function machineFilesMenuItems(target) {
  const state = machineFilesState, node = nodes.find(item => item.id === state.node);
  const old = '请先升级目标 Agent', mkdir = !node?.machine_file_mkdir && old, advanced = !state.advanced && old;
  const text = !target.editable && '仅支持查看 1 MB 以内的文本文件';
  const item = (label, run, off = false, danger = false) => ({ label, run, off, danger });
  if (target.kind === 'dir') return [
    item('进入', () => machineFilesEnter(target.path)),
    item(state.expanded.has(target.path) ? '收起' : '展开', () => machineFilesToggle(target.path, target.parent)),
    '-',
    item('新建文件夹', () => machineFilesMkdir(target.path), mkdir),
    item('上传到此文件夹', () => machineFilesChooseUpload(target.path), advanced),
    item('下载（zip）', () => machineFilesDownloadFolder(target.path), advanced),
    item('复制路径', () => machineFilesCopyPath(target.path)),
    '-',
    item('重命名', () => machineFilesRenameFolder(target.path), advanced),
    item('删除', () => machineFilesDeleteFolder(target.path), advanced, true),
  ];
  if (target.kind === 'file') return [
    item('查看', () => machineFilesView(target.path), text),
    item('编辑', () => machineFilesEdit(target.path), text),
    item('下载', () => machineFilesDownload(target.path)),
    item('复制路径', () => machineFilesCopyPath(target.path)),
    '-',
    item('移动', () => machineFilesMove(target.path), advanced),
    item('重命名', () => machineFilesRename(target.path)),
    item('删除', () => machineFilesDelete(target.path), false, true),
    '-',
    item('在所在文件夹新建文件夹', () => machineFilesMkdir(target.parent), mkdir),
  ];
  if (target.kind === 'other') return [
    item('复制路径', () => machineFilesCopyPath(target.path)),
    '-',
    item('在所在文件夹新建文件夹', () => machineFilesMkdir(target.parent), mkdir),
  ];
  return [
    item('新建文件夹', () => machineFilesMkdir(target.path), mkdir),
    item('上传文件', () => machineFilesChooseUpload(target.path)),
    item('刷新', () => machineFilesRefresh()),
  ];
}
function machineFilesMenuElement() {
  let menu = document.getElementById('machineFilesMenu');
  if (menu) return menu;
  menu = document.createElement('div');
  menu.id = 'machineFilesMenu'; menu.className = 'mf-menu'; menu.hidden = true;
  menu.setAttribute('role', 'menu'); menu.setAttribute('aria-label', '文件操作');
  menu.addEventListener('click', event => {
    const button = event.target.closest('button[data-mf-menu]');
    if (!button || button.disabled) return;
    const run = machineFilesMenuRuns[Number(button.dataset.mfMenu)];
    closeMachineFilesMenu(false);
    if (run) run();
  });
  menu.addEventListener('keydown', machineFilesMenuKey);
  menu.addEventListener('contextmenu', event => event.preventDefault());
  document.body.appendChild(menu);
  const outside = event => { if (!menu.hidden && !menu.contains(event.target)) closeMachineFilesMenu(false); };
  document.addEventListener('mousedown', outside, true);
  document.addEventListener('scroll', outside, true);
  window.addEventListener('resize', () => closeMachineFilesMenu(false));
  window.addEventListener('blur', () => closeMachineFilesMenu(false));
  return menu;
}
function machineFilesContextMenu(event) {
  const state = machineFilesState;
  if (!state) return;
  event.preventDefault();
  const row = event.target.closest('.mf-row');
  const target = row
    ? { kind: row.dataset.mfKind, path: row.dataset.mfPath, parent: row.dataset.mfParent, name: row.dataset.mfName, editable: row.dataset.mfEditable === '1' }
    : { kind: 'blank', path: state.current || state.root, name: state.current || state.root };
  let x = event.clientX, y = event.clientY;
  if (!x && !y) { // keyboard (Shift+F10 / menu key): open beside the focused row
    const rect = (row || event.currentTarget).getBoundingClientRect();
    x = rect.left + 24; y = rect.top + Math.min(rect.height, 28);
  }
  machineFilesMenuReturn = document.activeElement;
  const menu = machineFilesMenuElement();
  machineFilesMenuRuns = [];
  menu.innerHTML = `<div class="mf-menu-title" title="${esc(target.path)}">${esc(target.name)}</div>` + machineFilesMenuItems(target).map(item => {
    if (item === '-') return '<hr>';
    const index = machineFilesMenuRuns.push(item.run) - 1;
    return `<button type="button" role="menuitem" data-mf-menu="${index}" ${item.danger ? 'class="danger"' : ''} ${item.off ? `disabled title="${esc(item.off)}"` : ''}>${esc(item.label)}</button>`;
  }).join('');
  menu.hidden = false;
  const rect = menu.getBoundingClientRect();
  menu.style.left = Math.max(4, Math.min(x, innerWidth - rect.width - 4)) + 'px';
  menu.style.top = Math.max(4, Math.min(y, innerHeight - rect.height - 4)) + 'px';
  const first = menu.querySelector('button:not(:disabled)');
  if (first) first.focus({ preventScroll: true }); else menu.focus({ preventScroll: true });
}
// Touch screens: a long press opens the same menu. Android also sends
// contextmenu, which just opens it again in place.
let machineFilesPress = null;
function machineFilesTouch(event) {
  machineFilesTouchEnd();
  const touch = event.touches && event.touches[0];
  if (!touch || event.touches.length > 1) return;
  const press = { fired: false, x: touch.clientX, y: touch.clientY, target: event.target, tree: event.currentTarget };
  press.timer = setTimeout(() => {
    press.fired = true;
    machineFilesContextMenu({ preventDefault() {}, target: press.target, currentTarget: press.tree, clientX: press.x || 1, clientY: press.y || 1 });
  }, 550);
  machineFilesPress = press;
}
function machineFilesTouchMove(event) {
  const press = machineFilesPress, touch = event.touches && event.touches[0];
  if (press && !press.fired && (!touch || Math.abs(touch.clientX - press.x) > 10 || Math.abs(touch.clientY - press.y) > 10)) machineFilesTouchEnd();
}
function machineFilesTouchEnd(event) {
  const press = machineFilesPress;
  machineFilesPress = null;
  if (!press) return;
  clearTimeout(press.timer);
  // Lifting the finger after the menu opened must not also click the row.
  if (press.fired && event && event.cancelable) event.preventDefault();
}
function closeMachineFilesMenu(restoreFocus = true) {
  const menu = document.getElementById('machineFilesMenu');
  if (!menu || menu.hidden) return;
  menu.hidden = true;
  if (restoreFocus && machineFilesMenuReturn && document.contains(machineFilesMenuReturn)) machineFilesMenuReturn.focus();
  machineFilesMenuReturn = null;
}
function machineFilesMenuKey(event) {
  const buttons = [...event.currentTarget.querySelectorAll('button:not(:disabled)')];
  const index = buttons.indexOf(document.activeElement);
  if (event.key === 'Escape' || event.key === 'Tab') { event.preventDefault(); event.stopPropagation(); closeMachineFilesMenu(); return; }
  const move = { ArrowDown: index + 1, ArrowUp: index - 1, Home: 0, End: buttons.length - 1 }[event.key];
  if (move === undefined || !buttons.length) return;
  event.preventDefault(); event.stopPropagation();
  buttons[(move + buttons.length) % buttons.length].focus();
}
async function machineFilesMkdir(dir) {
  const state = machineFilesState;
  if (!state || !dir) return;
  const name = (prompt('新文件夹名称\n建在：' + dir, '') || '').trim();
  if (!name) return;
  try {
    await api('POST', machineFilesEndpoint(state), { op: 'mkdir', path: dir, new_name: name });
    if (machineFilesState !== state) return;
    toast('文件夹已创建：' + name);
    state.expanded.add(dir);
    await machineFilesLoad(dir);
  } catch (error) { toast('新建文件夹失败：' + error.message, true); }
}
function machineFilesChooseUpload(path) {
  const state = machineFilesState;
  if (!state) return;
  state.uploadTarget = path || state.current || state.root;
  document.getElementById('machineFilesUploadInput').click();
}
function machineFilesRender() {
  const state = machineFilesState, tree = document.getElementById('machineFilesTree');
  if (!state || !tree) return;
  const scroll = tree.scrollTop;
  tree.innerHTML = `<div style="font-weight:600;padding:8px 2px;overflow-wrap:anywhere">${esc(state.root)}</div>` + machineFilesRows(state.root);
  tree.scrollTop = scroll;
}
// The path box shows the current folder: the tree root, the folder last
// expanded, or after collapsing, the folder that contains it. The toolbar's
// upload and "上一级" act on it.
function machineFilesSetCurrent(path) {
  if (!machineFilesState) return;
  machineFilesState.current = path;
  document.getElementById('machineFilesPath').value = path;
}
async function machineFilesToggle(path, parent) {
  const state = machineFilesState;
  if (!state) return;
  if (state.expanded.has(path)) {
    state.expanded.delete(path);
    machineFilesSetCurrent(parent || machineFilesParent(path, state.win));
    machineFilesRender(); return;
  }
  state.expanded.add(path);
  machineFilesSetCurrent(path);
  machineFilesRender();
  if (!state.dirs.get(path)?.loaded) await machineFilesLoad(path);
}
async function machineFilesEnter(path) {
  const state = machineFilesState;
  if (!state) return;
  state.root = path; state.expanded.add(path);
  machineFilesSetCurrent(path);
  machineFilesRender();
  if (!state.dirs.get(path)?.loaded) await machineFilesLoad(path);
}
async function machineFilesGo() {
  const path = document.getElementById('machineFilesPath').value.trim(), state = machineFilesState;
  if (!state || !path) return;
  state.root = path; state.expanded.add(path);
  machineFilesSetCurrent(path);
  await machineFilesLoad(path);
}
async function machineFilesUp() {
  const state = machineFilesState;
  if (state) await machineFilesEnter(machineFilesParent(state.current || state.root, state.win));
}
async function machineFilesRefresh() {
  const state = machineFilesState;
  if (!state) return;
  for (const path of [state.root, ...state.expanded]) {
    if (machineFilesState !== state) return;
    await machineFilesLoad(path);
  }
}
async function machineFilesCopyPath(path) {
  try {
    if (navigator.clipboard?.writeText) await navigator.clipboard.writeText(path);
    else {
      const field = document.createElement('textarea'); field.value = path; field.style.position = 'fixed'; field.style.opacity = '0';
      document.body.appendChild(field); field.select(); const copied = document.execCommand('copy'); field.remove();
      if (!copied) throw new Error('浏览器未允许复制');
    }
    toast('已复制绝对路径');
  } catch (error) { toast('复制失败：' + error.message, true); }
}
async function machineFilesView(path, edit = false) {
  const state = machineFilesState;
  if (!state) return;
  try {
    const result = await api('POST', machineFilesEndpoint(state), { op:'read', path });
    if (machineFilesState !== state) return;
    state.editing = path;
    const editor = document.getElementById('machineFilesEditor');
    editor.hidden = false;
    editor.innerHTML = `<h3 class="d-sec" style="overflow-wrap:anywhere">${edit ? '编辑' : '查看'} · ${esc(path)}</h3><textarea id="machineFilesContent" spellcheck="false" ${edit ? '' : 'readonly'} style="width:100%;min-height:240px;font-family:ui-monospace,monospace">${esc(result.content || '')}</textarea><div class="responsive-toolbar">${edit ? '<button class="primary" onclick="machineFilesSave()">保存修改</button>' : ''}<button onclick="machineFilesCloseEditor()">返回目录</button></div>`;
    editor.scrollIntoView({block:'nearest'});
  } catch (error) { toast('查看失败：' + error.message, true); }
}
function machineFilesEdit(path) { return machineFilesView(path, true); }
function machineFilesCloseEditor() {
  if (machineFilesState) machineFilesState.editing = null;
  document.getElementById('machineFilesEditor').hidden = true;
}
async function machineFilesSave() {
  const state = machineFilesState;
  if (!state?.editing) return;
  try {
    await api('POST', machineFilesEndpoint(state), { op:'write', path:state.editing, content:document.getElementById('machineFilesContent').value });
    toast('文件已保存，旧内容已备份为 .bak');
    const parent = machineFilesParent(state.editing, state.win);
    machineFilesCloseEditor(); await machineFilesLoad(parent);
  } catch (error) { toast('保存失败：' + error.message, true); }
}
async function machineFilesRename(path) {
  const state = machineFilesState;
  if (!state) return;
  const oldName = path.split(state.win ? /\\/ : /\//).pop();
  const name = prompt('新文件名', oldName);
  if (!name || name === oldName) return;
  try { await api('POST', machineFilesEndpoint(state), { op:'rename', path, new_name:name }); toast('文件已重命名'); await machineFilesLoad(machineFilesParent(path,state.win)); }
  catch (error) { toast('重命名失败：' + error.message, true); }
}
async function machineFilesMove(path) {
  const state = machineFilesState;
  if (!state?.advanced) return;
  const destination = prompt('移动到哪个绝对目录？', state.root);
  if (!destination) return;
  try {
    await api('POST', machineFilesEndpoint(state), { op:'move', path, destination:destination.trim() });
    toast('文件已移动');
    await machineFilesLoad(machineFilesParent(path,state.win));
    if (state.expanded.has(destination) || state.root === destination) await machineFilesLoad(destination);
  } catch (error) { toast('移动失败：' + error.message, true); }
}
function machineFilesForgetBranch(path) {
  const state = machineFilesState;
  if (!state) return;
  const prefix = path + (state.win ? '\\' : '/');
  for (const key of state.dirs.keys()) if (key === path || key.startsWith(prefix)) state.dirs.delete(key);
  for (const key of state.expanded) if (key === path || key.startsWith(prefix)) state.expanded.delete(key);
  if (state.current === path || state.current?.startsWith(prefix)) machineFilesSetCurrent(machineFilesParent(path, state.win));
}
async function machineFilesRenameFolder(path) {
  const state = machineFilesState;
  if (!state?.advanced) return;
  const oldName = path.split(state.win ? /\\/ : /\//).pop(), name = prompt('新文件夹名',oldName);
  if (!name || name === oldName) return;
  try { await api('POST', machineFilesEndpoint(state), { op:'rename-dir', path, new_name:name }); machineFilesForgetBranch(path); toast('文件夹已重命名'); await machineFilesLoad(machineFilesParent(path,state.win)); }
  catch (error) { toast('重命名失败：' + error.message, true); }
}
async function machineFilesDeleteFolder(path) {
  const state = machineFilesState;
  if (!state?.advanced || !confirm('递归删除此文件夹及全部内容？此操作无法从页面恢复。\n' + path)) return;
  try { await api('POST', machineFilesEndpoint(state), { op:'delete-dir', path, confirm_path:path }); machineFilesForgetBranch(path); toast('文件夹已删除'); await machineFilesLoad(machineFilesParent(path,state.win)); }
  catch (error) { toast('删除失败：' + error.message, true); }
}
function machineFilesDownloadFolder(path) {
  if (!machineFilesState?.advanced) return;
  downloadTreeFile(machineFilesEndpoint() + '/download-folder?path=' + encodeURIComponent(path), path + '.zip');
}
async function machineFilesDelete(path) {
  const state = machineFilesState;
  if (!state || !confirm('确定删除目标机器上的文件？\n' + path)) return;
  try { await api('POST', machineFilesEndpoint(state), { op:'delete', path, confirm_path:path }); toast('文件已删除'); await machineFilesLoad(machineFilesParent(path,state.win)); }
  catch (error) { toast('删除失败：' + error.message, true); }
}
function machineFilesDownload(path) {
  if (!machineFilesState) return;
  downloadTreeFile(machineFilesEndpoint() + '/download?path=' + encodeURIComponent(path), path);
}
async function machineFilesUpload() {
  const state = machineFilesState, picker = document.getElementById('machineFilesUploadInput');
  if (!state || !picker.files?.length) return;
  const files = [...picker.files], replace = document.getElementById('machineFilesReplace').checked;
  const target = state.uploadTarget || state.root;
  picker.value = '';
  for (const file of files) {
    const path = machineFilesJoin(target, file.name, state.win), form = new FormData();
    form.append('path', path); form.append('replace', replace ? '1' : '0'); form.append('file', file);
    try {
      await uploadWithProgress(machineFilesEndpoint(state) + '/upload', form, `上传 ${file.name}`);
      if (machineFilesState !== state) return;
      toast(file.name + ' 已上传');
    } catch (error) { toast('上传失败：' + error.message, true); break; }
    finally { progHide(); }
  }
  if (machineFilesState === state) await machineFilesLoad(target);
}

async function copyOutputText(button) {
  const source = button.closest('.output-panel')?.querySelector('[data-copy-source]');
  if (!source || !source.textContent) { toast('暂无可复制的输出', true); return; }
  try {
    if (navigator.clipboard?.writeText) await navigator.clipboard.writeText(source.textContent);
    else {
      const input = document.createElement('textarea'); input.value = source.textContent; input.style.cssText = 'position:fixed;left:-10000px;top:0';
      document.body.appendChild(input); input.select(); const copied = document.execCommand('copy'); input.remove();
      if (!copied) throw new Error('浏览器未允许复制');
    }
    toast('输出已复制');
  } catch (error) { toast('复制失败：' + error.message, true); }
}
function textOutputHtml(value, error = false) {
  return `<div class="output-panel${error ? ' is-error' : ''}"><button class="output-copy" type="button" title="复制输出" aria-label="复制输出" onclick="copyOutputText(this)">⧉</button><pre class="output-content" data-copy-source>${esc(value)}</pre></div>`;
}
const commandHistoryLimit = 20;
function commandHistoryKey(kind, scope) { return 'jp_command_history_v1_' + encodeURIComponent(myUsername) + '_' + kind + '_' + encodeURIComponent(scope); }
function readCommandHistory(kind, scope) {
  if (!myUsername || !scope) return [];
  try {
    const entries = JSON.parse(localStorage.getItem(commandHistoryKey(kind, scope)) || '[]');
    return Array.isArray(entries) ? entries.filter(value => typeof value === 'string' && value.length <= 16384).slice(0, commandHistoryLimit) : [];
  } catch (_) { return []; }
}
function rememberCommandHistory(kind, scope, command) {
  if (!myUsername || !scope || !command.trim() || command.length > 16384) return;
  const entries = [command, ...readCommandHistory(kind, scope).filter(value => value !== command)].slice(0, commandHistoryLimit);
  try { localStorage.setItem(commandHistoryKey(kind, scope), JSON.stringify(entries)); } catch (_) {}
}
function removeCommandHistory(kind, scope, index) {
  if (!myUsername || !scope) return;
  const entries = readCommandHistory(kind, scope);
  if (!Number.isInteger(index) || index < 0 || index >= entries.length) return;
  entries.splice(index, 1);
  try {
    if (entries.length) localStorage.setItem(commandHistoryKey(kind, scope), JSON.stringify(entries));
    else localStorage.removeItem(commandHistoryKey(kind, scope));
  } catch (_) {}
}
function clearCommandHistory(kind, scope) {
  if (!myUsername || !scope) return;
  try { localStorage.removeItem(commandHistoryKey(kind, scope)); } catch (_) {}
}
function closeNodeActionsMenu() { const menu = document.getElementById('nodeActionsMenu'); if (menu) menu.open = false; }
document.addEventListener('click', event => { const menu = document.getElementById('nodeActionsMenu'); if (menu && !menu.contains(event.target)) menu.open = false; });
function browserTimeZone() { return Intl.DateTimeFormat().resolvedOptions().timeZone || 'Etc/UTC'; }
function formatSystemLocalTime(value) {
  const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}:\d{2}:\d{2})(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.exec(String(value || ''));
  return match ? `${match[1]}/${Number(match[2])}/${Number(match[3])} ${match[4]}` : String(value || '—');
}
function renderClientSystemTime() {
  document.getElementById('systemTimeClient').textContent = new Date().toLocaleString() + ' · ' + browserTimeZone();
}
async function openSystemTime() {
  const node = nodes.find(item => item.id === selId);
  if (!assignedRoleAction('machine.time', canManage()) || !node || !node.online || !node.system_time) return;
  systemTimeState = { node: node.id, delay: 0, busy: false };
  document.getElementById('systemTimeTitle').textContent = '同步系统时间与时区 · ' + (node.label || node.name);
  renderClientSystemTime();
  openDrawer('systemTimeDrawer');
  await refreshSystemTime();
}
async function refreshSystemTime() {
  const state = systemTimeState;
  if (!state || state.busy) return;
  state.busy = true;
  document.getElementById('systemTimeAgent').textContent = '读取中…';
  renderClientSystemTime();
  const started = performance.now();
  try {
    const result = await api('GET', '/api/nodes/' + encodeURIComponent(state.node) + '/system-time');
    if (systemTimeState !== state) return;
    state.delay = Math.max(0, Math.min(5000, Math.round((performance.now() - started) / 2)));
    document.getElementById('systemTimeAgent').textContent = formatSystemLocalTime(result.local_time) + ' · ' + result.time_zone;
    document.getElementById('systemTimeDelay').textContent = '估计单程连接延迟：' + state.delay + 'ms';
    document.getElementById('systemTimeMessage').textContent = '';
  } catch (e) {
    if (systemTimeState === state) document.getElementById('systemTimeMessage').textContent = '读取失败：' + e.message;
  } finally { state.busy = false; }
}
async function submitSystemTime() {
  const state = systemTimeState;
  if (!state || state.busy) return;
  const zone = browserTimeZone();
  if (!confirm('将当前电脑时间和时区 ' + zone + ' 同步到目标机器？请确认电脑时间准确。')) return;
  state.busy = true;
  document.getElementById('systemTimeSubmit').disabled = true;
  document.getElementById('systemTimeMessage').textContent = '正在同步…';
  try {
    const result = await api('POST', '/api/nodes/' + encodeURIComponent(state.node) + '/system-time', { client_utc_ms: Date.now(), time_zone: zone, estimated_one_way_ms: state.delay });
    if (systemTimeState !== state) return;
    document.getElementById('systemTimeAgent').textContent = formatSystemLocalTime(result.local_time) + ' · ' + result.time_zone;
    document.getElementById('systemTimeMessage').textContent = '同步完成。';
    renderClientSystemTime();
  } catch (e) {
    if (systemTimeState === state) document.getElementById('systemTimeMessage').textContent = '同步失败：' + e.message;
  } finally { state.busy = false; document.getElementById('systemTimeSubmit').disabled = false; }
}
async function openMachineEnv() {
  const node = nodes.find(item => item.id === selId);
  if (!assignedRoleAction('machine.env', canOperate()) || !node || !node.online || !node.machine_env) { toast('目标 Agent 尚不支持机器环境变量，请先升级并连接。', true); return; }
  machineEnvState = { node: node.id, revision: '', busy: false };
  document.getElementById('machineEnvTitle').textContent = '机器环境变量 · ' + (node.label || node.name);
  openDrawer('machineEnvDrawer');
  await refreshMachineEnv();
}

async function refreshMachineEnv() {
  const state = machineEnvState;
  if (!state || state.busy) return;
  state.busy = true;
  const message = document.getElementById('machineEnvMessage');
  message.textContent = '正在读取…';
  try {
    const result = await api('GET', '/api/nodes/' + encodeURIComponent(state.node) + '/machine-env');
    if (machineEnvState !== state) return;
    state.revision = result.revision;
    document.getElementById('machineEnvText').value = Object.keys(result.values || {}).sort().map(key => key + '=' + result.values[key]).join('\n');
    message.textContent = '已读取。修改后保存；已运行的服务需重启后生效。';
  } catch (e) {
    if (machineEnvState === state) message.textContent = '读取失败：' + e.message;
  } finally {
    state.busy = false;
    if (machineEnvState === state) document.getElementById('machineEnvSave').disabled = !state.revision;
  }
}

function parseMachineEnvInput(text) {
  const values = Object.create(null);
  for (const line of text.replace(/\r\n/g, '\n').split('\n')) {
    if (!line.trim()) continue;
    const i = line.indexOf('=');
    const name = i < 0 ? '' : line.slice(0, i).trim();
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name) || Object.prototype.hasOwnProperty.call(values, name)) throw new Error('变量名无效或重复：' + (name || line));
    values[name] = line.slice(i + 1);
  }
  return values;
}

async function saveMachineEnv() {
  const state = machineEnvState;
  if (!state || state.busy || !state.revision) return;
  let values;
  try { values = parseMachineEnvInput(document.getElementById('machineEnvText').value); }
  catch (e) { toast(e.message, true); return; }
  state.busy = true;
  document.getElementById('machineEnvSave').disabled = true;
  const message = document.getElementById('machineEnvMessage');
  message.textContent = '正在保存…';
  try {
    const result = await api('PUT', '/api/nodes/' + encodeURIComponent(state.node) + '/machine-env', { values, expected: state.revision });
    if (machineEnvState !== state) return;
    state.revision = result.revision;
    message.textContent = '已保存。以后由 Agent 启动的服务将使用新环境变量；运行中的服务需重启。';
    toast('机器环境变量已保存');
  } catch (e) {
    if (machineEnvState === state) { message.textContent = '保存失败：' + e.message; toast(message.textContent, true); }
  } finally {
    state.busy = false;
    if (machineEnvState === state) document.getElementById('machineEnvSave').disabled = false;
  }
}

function openDrawer(id) {
  toggleSidebar(false);
  if (id !== 'accountDrawer') closeAccountDialogs();
  if (id !== 'machineEnvDrawer') { machineEnvState = null; document.getElementById('machineEnvText').value = ''; }
  if (id !== 'systemTimeDrawer') systemTimeState = null;
  if (id !== 'terminalDrawer') { terminalState = null; document.getElementById('terminalCommand').value = ''; document.getElementById('terminalOutput').textContent = ''; }
  if (id !== 'machineFilesDrawer') machineFilesState = null;
  if (id !== 'machineWebDrawer') machineWebState = null;
  if (id !== 'diskDrawer') diskState = null;
  if (id !== 'sysPkgDrawer') closeSystemPackagesDrawer();
  if (id !== 'resourceTuneDrawer') closeResourceTune();
  if (id !== 'auditDrawer') leaveAuditFull();
  if (id !== 'nacosManageDrawer') nacosManageState = null;
  if (id !== 'serviceDrawer') closeServiceDrawer();
  document.querySelectorAll('.drawer.open').forEach(drawer => { if (drawer.id !== id) drawer.classList.remove('open'); });
  if (id !== 'logDrawer') { logSvc = null; logReadTicket++; logBusy = false; stopLogTimer(); }
  if (id !== 'updDrawer' && updTimer) { clearInterval(updTimer); updTimer = null; }
  document.getElementById('drawerBg').style.display = 'block';
  const d = document.getElementById(id);
  d.style.width = clampDrawerWidth(drawerWidth(id)) + 'px';
  d.classList.add('open');
}

// 拖拽左边缘调整抽屉宽度，宽度记忆在本浏览器
function startResize(e, id) {
  if (e.button !== 0) return;
  e.preventDefault();
  const d = document.getElementById(id);
  const handle = e.target;
  handle.classList.add('active');
  d.style.transition = 'none';
  document.body.classList.add('resizing');
  const onMove = ev => {
    const w = clampDrawerWidth(window.innerWidth - ev.clientX);
    d.style.width = w + 'px';
  };
  const onUp = () => {
    document.removeEventListener('mousemove', onMove);
    document.removeEventListener('mouseup', onUp);
    window.removeEventListener('blur', onUp);
    document.body.classList.remove('resizing');
    handle.classList.remove('active');
    d.style.transition = '';
    try { localStorage.setItem(drawerWidthKey(id), Math.round(d.getBoundingClientRect().width)); } catch (err) {}
  };
  document.addEventListener('mousemove', onMove);
  document.addEventListener('mouseup', onUp);
  window.addEventListener('blur', onUp);
}

function closeDrawers() {
  closeAccountDialogs();
  closeServiceDrawer();
  machineEnvState = null;
  systemTimeState = null;
  terminalState = null;
  machineFilesState = null;
  machineWebState = null;
  diskState = null;
  closeSystemPackagesDrawer();
  closeResourceTune();
  leaveAuditFull();
  document.getElementById('terminalCommand').value = '';
  document.getElementById('terminalOutput').textContent = '';
  document.getElementById('machineEnvText').value = '';
  nacosManageState = null;
  document.getElementById('drawerBg').style.display = 'none';
  // Close every drawer, so a newly added drawer cannot be left open.
  document.querySelectorAll('.drawer.open').forEach(drawer => drawer.classList.remove('open'));
  logSvc = null;
  logReadTicket++;
  logBusy = false;
  stopLogTimer();
  if (updTimer) { clearInterval(updTimer); updTimer = null; }
}
