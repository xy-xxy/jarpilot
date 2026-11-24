// ---- 磁盘：查看与挂载（仅 Linux Agent，管理员）----
let diskState = null;
const diskActionNames = { mount: '挂载', format: '格式化并挂载', persist: '设为开机自动挂载' };

function canManageDisks(node) { return canManage() && roleActionAllowed('machine.terminal') && !!node && node.online && !!node.disk_mount; }

function openDisks() {
  const node = nodes.find(n => n.id === selId);
  if (!canManageDisks(node)) { toast(node && !node.disk_mount ? '请先升级目标 Agent 到 0.64.0。' : '仅管理员可管理磁盘。', true); return; }
  diskState = { node: node.id, list: null, error: '', device: '', busy: false, form: null };
  document.getElementById('diskTitle').textContent = '磁盘 · ' + (node.label || node.name);
  openDrawer('diskDrawer');
  renderDisks();
  loadDisks();
}

function diskDrawerOpen(state) { return !!state && diskState === state && document.getElementById('diskDrawer').classList.contains('open'); }

async function loadDisks() {
  const state = diskState;
  if (!diskDrawerOpen(state)) return;
  try {
    state.list = await api('GET', `/api/nodes/${encodeURIComponent(state.node)}/disks`);
    state.error = '';
  } catch (e) { state.error = e.message; }
  if (diskDrawerOpen(state)) renderDisks();
}

function diskVolume(device) { return (diskState && diskState.list && diskState.list.volumes || []).find(v => v.device === device); }

function diskStatus(volume, hasChildren) {
  if (volume.mount_point === '[SWAP]') return ['stopped', '交换分区'];
  if (volume.mount_point) return ['running', '已挂载'];
  if (hasChildren) return ['stopped', '含分区'];
  if (volume.action === 'format') return ['backoff', '空盘，未使用'];
  if (volume.action === 'mount') return ['backoff', '未挂载'];
  return ['stopped', volume.blocked || '不可用'];
}

function diskVolumeHtml(volume, volumes) {
  const children = volumes.filter(v => v.parent === volume.name), [tag, label] = diskStatus(volume, children.length > 0);
  const total = volume.used !== undefined && volume.available !== undefined ? volume.used + volume.available : 0, percent = total ? volume.used / total * 100 : 0;
  const facts = [fmtGB(volume.size), volume.model, volume.fstype, volume.label ? '卷标 ' + volume.label : ''].filter(Boolean);
  const persistent = volume.mount_point && volume.mount_point.startsWith('/') ? volume.persistent ? '<span class="tag ok" title="/etc/fstab 中有配置">开机自动挂载</span>' : volume.action === 'persist' ? '<span class="tag backoff" title="重启机器后不会自动挂载">重启后失效</span>' : '' : '';
  const open = diskState.device === volume.device;
  return `<div class="disk-item${volume.parent ? ' disk-child' : ''}" data-device="${esc(volume.device)}">
    <div class="disk-row"><div class="disk-main"><b>${esc(volume.name)}</b> <span class="tag ${tag}">${esc(label)}</span>${persistent}
        <div class="svc-sub">${facts.map(esc).join(' · ')}${volume.mount_point && volume.mount_point.startsWith('/') ? ` · <b>${esc(volume.mount_point)}</b>` : volume.configured_point ? ` · 已配置挂载到 ${esc(volume.configured_point)}` : ''}</div>
        ${total ? `<div class="disk-usage"><div class="physical-disk-track"><span style="width:${percent.toFixed(1)}%;background:${meterColor(percent)}"></span></div><small>已用 ${fmtGB(volume.used)} / ${fmtGB(total)}</small></div>` : ''}</div>
      ${volume.action ? `<button type="button" class="${volume.action === 'persist' ? '' : 'primary'}" data-role-action="machine.terminal" onclick="selectDisk(${jsArg(volume.device)})" ${diskState.busy ? 'disabled' : ''}>${open ? '收起' : volume.action === 'persist' ? '设为自动挂载' : '挂载…'}</button>` : ''}</div>
    ${open ? diskFormHtml(volume) : ''}
    ${children.map(child => diskVolumeHtml(child, volumes)).join('')}
  </div>`;
}

function renderDisks() {
  const body = document.getElementById('diskBody'), state = diskState;
  if (!body || !state) return;
  if (state.error && !state.list) { body.innerHTML = `<div class="err-text">读取磁盘失败：${esc(state.error)}</div><div style="margin-top:10px"><button type="button" onclick="loadDisks()">重试</button></div>`; return; }
  if (!state.list) { body.innerHTML = '<div class="d-note">正在读取磁盘…</div>'; return; }
  if (!state.list.supported) { body.innerHTML = `<div class="empty-guide"><p>${esc(state.list.reason || '此机器不支持挂载磁盘。')}</p></div>`; return; }
  const volumes = state.list.volumes || [], names = new Set(volumes.map(v => v.name));
  const roots = volumes.filter(v => !v.parent || !names.has(v.parent)), waiting = volumes.filter(v => v.action === 'mount' || v.action === 'format').length;
  body.innerHTML = `${state.message ? `<div class="notice-ok" role="status">${esc(state.message)}</div>` : ''}
    <div class="d-note">${waiting ? `有 ${waiting} 个磁盘或分区还没有挂载。` : '没有等待挂载的磁盘。'}LVM、软 RAID、加密卷和带分区表的盘只显示，不在这里修改。</div>
    <div class="disk-list">${roots.map(v => diskVolumeHtml(v, volumes)).join('')}</div>`;
  updateDiskSubmit();
}

// ---- 挂载表单 ----
function selectDisk(device) {
  const state = diskState, volume = diskVolume(device);
  if (!state || state.busy || !volume) return;
  if (state.device === device) { state.device = ''; state.form = null; renderDisks(); return; }
  const suggested = state.list.suggested || [];
  state.device = device;
  state.message = '';
  state.form = { point: volume.configured_point || suggested[0] || '/data', fstype: (state.list.filesystems || [])[0] || '', persistent: true, confirm: '', browse: null, error: '' };
  renderDisks();
}

function diskFormHtml(volume) {
  const form = diskState.form, busy = diskState.busy ? 'disabled' : '';
  if (volume.action === 'persist') return `<div class="disk-form"><div class="d-note">在 /etc/fstab 写入 UUID=${esc(volume.uuid)}，重启后自动挂载到 ${esc(volume.mount_point)}。写入前备份 fstab；磁盘缺失时不影响开机（nofail）。</div>
    <div id="diskError" class="err-text" role="alert">${esc(form.error)}</div>
    <div class="dialog-actions"><button type="button" onclick="selectDisk(${jsArg(volume.device)})" ${busy}>取消</button><button type="button" id="diskSubmit" class="primary" onclick="submitDisk()"></button></div></div>`;
  const fixed = !!volume.configured_point;
  const suggested = (diskState.list.suggested || []);
  const format = volume.action === 'format';
  return `<div class="disk-form"><div class="form-grid">
      <div class="f-wide"><label for="diskPoint">挂载目录 *</label><div class="f-inline"><input id="diskPoint" value="${esc(form.point)}" ${fixed || diskState.busy ? 'readonly' : ''} spellcheck="false" oninput="diskState.form.point=this.value.trim();updateDiskSubmit()">
          ${fixed ? '' : `<button type="button" onclick="toggleDiskBrowse()" ${busy}>${form.browse ? '收起目录' : '选择目录'}</button>`}</div>
        <div class="f-hint">${fixed ? '/etc/fstab 中已配置到这个目录' : '可填新目录，会自动创建；已有目录必须是空的'}</div>
        ${fixed || !suggested.length ? '' : `<div class="disk-suggest">常用：${suggested.map(point => `<button type="button" onclick="setDiskPoint(${jsArg(point)})" ${busy}>${esc(point)}</button>`).join('')}</div>`}
        ${form.browse ? diskBrowseHtml(form.browse) : ''}</div>
      ${format ? `<div><label for="diskFs">文件系统</label><select id="diskFs" onchange="diskState.form.fstype=this.value" ${busy}>${(diskState.list.filesystems || []).map(name => `<option value="${name}" ${name === form.fstype ? 'selected' : ''}>${name}</option>`).join('')}</select></div>` : ''}
      <div class="chk"><input id="diskPersistent" type="checkbox" ${form.persistent || fixed ? 'checked' : ''} ${fixed ? 'disabled' : busy} onchange="diskState.form.persistent=this.checked"><label for="diskPersistent">开机自动挂载（写入 /etc/fstab）</label></div>
    </div>
    ${format ? `<div class="notice-bad"><b>${esc(volume.name)} 将被格式化</b><div>这块盘上没有检测到文件系统、分区表或其它数据签名。格式化后盘上内容无法恢复，请确认是 ${fmtGB(volume.size)} 的这一块。</div>
      <label class="remove-confirm" style="margin-top:8px">输入设备名 <b>${esc(volume.name)}</b> 确认<input id="diskConfirm" autocomplete="off" spellcheck="false" value="${esc(form.confirm)}" ${busy} oninput="diskState.form.confirm=this.value;updateDiskSubmit()"></label></div>` : ''}
    <div id="diskError" class="err-text" role="alert">${esc(form.error)}</div>
    <div class="dialog-actions"><button type="button" onclick="selectDisk(${jsArg(volume.device)})" ${busy}>取消</button><button type="button" id="diskSubmit" class="${format ? 'danger' : 'primary'}" onclick="submitDisk()"></button></div></div>`;
}

function setDiskPoint(point) { if (!diskState || diskState.busy || !diskState.form) return; diskState.form.point = point; diskState.form.error = ''; renderDisks(); }

function updateDiskSubmit() {
  const button = document.getElementById('diskSubmit'), state = diskState, volume = state && diskVolume(state.device);
  if (!button || !volume) return;
  const format = volume.action === 'format';
  button.textContent = state.busy ? (format ? '正在格式化并挂载…' : '正在处理…') : volume.action === 'mount' ? `挂载到 ${state.form.point || '…'}` : diskActionNames[volume.action];
  button.disabled = state.busy || volume.action !== 'persist' && !/^\/[^\s"'\\#]+$/.test(state.form.point) || format && (state.form.confirm !== volume.name || !state.form.fstype);
}

// ---- 目录选择 ----
async function toggleDiskBrowse() {
  const form = diskState && diskState.form;
  if (!form || diskState.busy) return;
  if (form.browse) { form.browse = null; renderDisks(); return; }
  // Start beside the directory typed so far.
  await browseDiskDir(form.point.replace(/\/[^/]*$/, '') || '/', true);
}

async function browseDiskDir(path, fallback = false) {
  const state = diskState, form = state && state.form;
  if (!form || state.busy) return;
  form.browse = { path, loading: true };
  renderDisks();
  try {
    const result = await api('POST', `/api/nodes/${encodeURIComponent(state.node)}/disks/dirs`, { path });
    if (!diskDrawerOpen(state) || state.form !== form || !form.browse || form.browse.path !== path) return;
    form.browse = result;
  } catch (e) {
    if (!diskDrawerOpen(state) || state.form !== form || !form.browse) return;
    if (fallback && path !== '/') { await browseDiskDir('/'); return; }
    form.browse = { path, error: e.message, dirs: [] };
  }
  renderDisks();
}

function diskBrowseHtml(browse) {
  const parts = browse.path.split('/').filter(Boolean);
  const crumbs = [`<button type="button" onclick="browseDiskDir('/')">/</button>`, ...parts.map((part, i) => `<button type="button" onclick="browseDiskDir(${jsArg('/' + parts.slice(0, i + 1).join('/'))})">${esc(part)}</button>`)].join('<span>›</span>');
  if (browse.loading) return `<div class="disk-browse"><div class="disk-crumbs">${crumbs}</div><div class="d-note">正在读取目录…</div></div>`;
  const join = name => (browse.path === '/' ? '' : browse.path) + '/' + name;
  return `<div class="disk-browse"><div class="disk-crumbs">${crumbs}</div>
    ${browse.error ? `<div class="err-text">${esc(browse.error)}</div>` : `
    <div class="disk-dirs">${(browse.dirs || []).map(dir => `<div class="disk-dir"><button type="button" class="disk-dir-name" onclick="browseDiskDir(${jsArg(dir.path)})" title="进入 ${esc(dir.path)}">${esc(dir.name)}</button>
      ${dir.usable ? `<button type="button" onclick="setDiskPoint(${jsArg(dir.path)})">选用</button>` : `<small title="${esc(dir.reason || '')}">${dir.mounted ? '已挂载' : /不是空的/.test(dir.reason || '') ? '非空' : /系统目录/.test(dir.reason || '') ? '系统目录' : '不可用'}</small>`}</div>`).join('') || '<div class="d-note">没有子目录</div>'}${browse.truncated ? '<div class="d-note">目录较多，只显示前 500 个</div>' : ''}</div>
    <div class="f-inline disk-newdir"><input id="diskNewDir" placeholder="新目录名" spellcheck="false"><button type="button" onclick="const name=document.getElementById('diskNewDir').value.trim().replace(/^\\/+|\\/+$/g,'');if(name)setDiskPoint(${jsArg(join(''))}+name)">在此新建并选用</button>${browse.usable ? `<button type="button" onclick="setDiskPoint(${jsArg(browse.path)})">选用当前目录</button>` : ''}</div>`}</div>`;
}

async function submitDisk() {
  const state = diskState, volume = state && diskVolume(state.device), form = state && state.form;
  if (!volume || !form || state.busy || document.getElementById('diskSubmit').disabled) return;
  const payload = { device: volume.device, size: volume.size, uuid: volume.uuid || '', action: volume.action };
  if (volume.action !== 'persist') Object.assign(payload, { mount_point: form.point, persistent: form.persistent });
  if (volume.action === 'format') Object.assign(payload, { fstype: form.fstype, confirm: form.confirm });
  state.busy = true; form.error = ''; form.browse = null; renderDisks();
  try {
    const result = await api('POST', `/api/nodes/${encodeURIComponent(state.node)}/disks/mount`, payload);
    state.busy = false; state.device = ''; state.form = null;
    state.message = `${result.formatted ? '已格式化为 ' + result.fstype + '，' : ''}${volume.action === 'persist' ? `${result.mount_point} 已设为开机自动挂载` : `${result.device} 已挂载到 ${result.mount_point}${result.persistent ? '，重启后自动挂载' : ''}`}${result.warning ? '。' + result.warning : ''}`;
    toast(state.message, !!result.warning && !result.persistent);
    await loadDisks();
    if (selId === state.node) pollSysInfo();
  } catch (e) {
    state.busy = false; form.error = e.message;
    toast('磁盘操作失败：' + e.message, true);
    // The volume may have changed (for instance, formatted but not mounted).
    await loadDisks();
    if (diskDrawerOpen(state)) renderDisks();
  }
}
