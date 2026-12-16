// ---- 磁盘：查看与挂载（仅 Linux Agent，管理员）----
let diskState = null;
const diskActionNames = { mount: '挂载', format: '格式化并挂载', persist: '设为开机自动挂载' };

function canManageDisks(node) { return assignedRoleAction('machine.terminal', canManage()) && !!node && node.online && !!node.disk_mount; }

function openDisks() {
  const node = nodes.find(n => n.id === selId);
  if (!canManageDisks(node)) { toast(node && !node.disk_mount ? '请先升级目标 Agent 到 0.64.0。' : '仅管理员可管理磁盘。', true); return; }
  diskState = { node: node.id, list: null, error: '', noticeError: '', device: '', busy: false, form: null };
  document.getElementById('diskTitle').textContent = '磁盘 · ' + (node.label || node.name);
  openDrawer('diskDrawer');
  renderDisks();
  loadDisks();
}

function diskDrawerOpen(state) { return !!state && diskState === state && document.getElementById('diskDrawer').classList.contains('open'); }

function diskDefaultForm(state, volume, error = '') {
  const suggested = (state.list && state.list.suggested) || [], filesystems = (state.list && state.list.filesystems) || [];
  const managed = diskManagedMounted(volume);
  return managed ? {
    kind: 'mounted',
    mode: 'remount',
    point: volume.mount_point || '/data',
    fstype: filesystems.includes(volume.fstype) ? volume.fstype : (filesystems[0] || ''),
    persistent: !!volume.persistent,
    removeFstab: true,
    confirm: '',
    browse: null,
    error
  } : {
    kind: 'unmounted',
    mode: volume.action,
    point: volume.configured_point || suggested[0] || '/data',
    fstype: filesystems[0] || '',
    persistent: true,
    removeFstab: true,
    confirm: '',
    browse: null,
    error
  };
}

function syncDiskFormWithList(state) {
  if (!state || !state.list || !state.device) return;
  const volume = diskVolume(state.device), prevError = state.form && state.form.error || '';
  if (!volume || (!diskManagedMounted(volume) && !volume.action)) {
    if (prevError) state.noticeError = prevError;
    state.device = '';
    state.form = null;
    return;
  }
  if (diskManagedMounted(volume)) {
    if (!state.form || state.form.kind !== 'mounted' || !volume.actions.includes(state.form.mode)) {
      state.form = diskDefaultForm(state, volume, prevError);
    }
  } else if (!state.form || state.form.kind !== 'unmounted' || state.form.mode !== volume.action) {
    state.form = diskDefaultForm(state, volume, prevError);
  }
}

async function loadDisks(keepNotice = false) {
  const state = diskState;
  if (!diskDrawerOpen(state) || state.busy) return;
  if (!keepNotice) state.noticeError = '';
  try {
    state.list = await api('GET', `/api/nodes/${encodeURIComponent(state.node)}/disks`);
    state.error = '';
    syncDiskFormWithList(state);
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

function diskManagedMounted(volume) { return !!(volume && Array.isArray(volume.actions) && volume.actions.includes('remount')); }

function diskVolumeHtml(volume, volumes) {
  const children = volumes.filter(v => v.parent === volume.name), [tag, label] = diskStatus(volume, children.length > 0);
  const total = volume.used !== undefined && volume.available !== undefined ? volume.used + volume.available : 0, percent = total ? volume.used / total * 100 : 0;
  const facts = [fmtGB(volume.size), volume.model, volume.fstype, volume.label ? '卷标 ' + volume.label : ''].filter(Boolean);
  const readOnly = volume.mount_read_only ? '<span class="tag backoff" title="当前文件系统以只读方式挂载">只读挂载</span>' : '';
  const canPersist = volume.action === 'persist' || Array.isArray(volume.actions) && volume.actions.includes('persist');
  const persistent = volume.mount_point && volume.mount_point.startsWith('/') ? volume.persistent ? '<span class="tag ok" title="/etc/fstab 中有配置">开机自动挂载</span>' : canPersist ? '<span class="tag backoff" title="重启机器后不会自动挂载">重启后失效</span>' : '' : '';
  const managed = diskManagedMounted(volume), open = diskState.device === volume.device;
  const actionBtn = managed
    ? `<button type="button" data-role-action="machine.terminal" onclick="selectDisk(${jsArg(volume.device)})" ${diskState.busy ? 'disabled' : ''}>${open ? '收起' : '重新挂载…'}</button>`
    : volume.action
      ? `<button type="button" class="${volume.action === 'persist' ? '' : 'primary'}" data-role-action="machine.terminal" onclick="selectDisk(${jsArg(volume.device)})" ${diskState.busy ? 'disabled' : ''}>${open ? '收起' : volume.action === 'persist' ? '设为自动挂载' : '挂载…'}</button>`
      : '';
  return `<div class="disk-item${volume.parent ? ' disk-child' : ''}" data-device="${esc(volume.device)}">
    <div class="disk-row"><div class="disk-main"><b>${esc(volume.name)}</b> <span class="tag ${tag}">${esc(label)}</span>${readOnly}${persistent}
        <div class="svc-sub">${facts.map(esc).join(' · ')}${volume.mount_point && volume.mount_point.startsWith('/') ? ` · <b>${esc(volume.mount_point)}</b>` : volume.configured_point ? ` · 已配置挂载到 ${esc(volume.configured_point)}` : ''}</div>
        ${volume.mount_point && volume.mount_point !== '[SWAP]' && volume.blocked ? `<div class="f-hint">${esc(volume.blocked)}</div>` : ''}
        ${total ? `<div class="disk-usage"><div class="physical-disk-track"><span style="width:${percent.toFixed(1)}%;background:${meterColor(percent)}"></span></div><small>已用 ${fmtGB(volume.used)} / ${fmtGB(total)}</small></div>` : ''}</div>
      ${actionBtn}</div>
    ${open ? diskFormHtml(volume) : ''}
    ${children.map(child => diskVolumeHtml(child, volumes)).join('')}
  </div>`;
}

function renderDisks() {
  const body = document.getElementById('diskBody'), state = diskState, refreshBtn = document.getElementById('diskRefreshBtn');
  if (refreshBtn) refreshBtn.disabled = !!(state && state.busy);
  if (!body || !state) return;
  if (state.error && !state.list) { body.innerHTML = `<div class="err-text">读取磁盘失败：${esc(state.error)}</div><div style="margin-top:10px"><button type="button" onclick="loadDisks()">重试</button></div>`; return; }
  if (!state.list) { body.innerHTML = '<div class="d-note">正在读取磁盘…</div>'; return; }
  if (!state.list.supported) { body.innerHTML = `<div class="empty-guide"><p>${esc(state.list.reason || '此机器不支持挂载磁盘。')}</p></div>`; return; }
  const volumes = state.list.volumes || [], names = new Set(volumes.map(v => v.name));
  const roots = volumes.filter(v => !v.parent || !names.has(v.parent)), waiting = volumes.filter(v => v.action === 'mount' || v.action === 'format').length;
  body.innerHTML = `${state.message ? `<div class="notice-ok" role="status">${esc(state.message)}</div>` : ''}${state.noticeError && !state.device ? `<div id="diskError" class="err-text" role="alert" style="margin-bottom:10px">${esc(state.noticeError)}</div>` : ''}
    <div class="d-note">${waiting ? `有 ${waiting} 个磁盘或分区还没有挂载。` : '没有等待挂载的磁盘。'}已挂载的数据盘支持重新挂载、更换目录、卸载或重新格式化；系统盘、LVM、软 RAID、加密卷和带分区表的盘不在这里修改。</div>
    <div class="disk-list">${roots.map(v => diskVolumeHtml(v, volumes)).join('')}</div>`;
  updateDiskSubmit();
}

// ---- 挂载表单 ----
function selectDisk(device) {
  const state = diskState, volume = diskVolume(device);
  if (!state || state.busy || !volume) return;
  if (!diskManagedMounted(volume) && !volume.action) return;
  if (state.device === device) { state.device = ''; state.form = null; renderDisks(); return; }
  state.device = device;
  state.message = '';
  state.noticeError = '';
  state.form = diskDefaultForm(state, volume);
  renderDisks();
}

function setDiskMode(mode) {
  const state = diskState, volume = state && diskVolume(state.device), form = state && state.form;
  if (!volume || !form || state.busy || !diskManagedMounted(volume) || !volume.actions.includes(mode)) return;
  const filesystems = state.list.filesystems || [];
  form.mode = mode;
  form.point = volume.mount_point || '/data';
  form.fstype = filesystems.includes(volume.fstype) ? volume.fstype : (filesystems[0] || '');
  form.persistent = !!volume.persistent;
  form.removeFstab = true;
  form.confirm = '';
  form.browse = null;
  form.error = '';
  renderDisks();
}

function diskFormHtml(volume) {
  const form = diskState.form, busy = diskState.busy ? 'disabled' : '';
  if (diskManagedMounted(volume)) {
    const modes = [
      ['remount', '重新挂载 / 更换目录', ''],
      ['unmount', '仅卸载', ''],
      ['reformat', '重新格式化并挂载', 'seg-bad']
    ].filter(([key]) => volume.actions.includes(key));
    const modeBar = `<div class="disk-modes"><span class="seg" role="group" aria-label="已挂载磁盘操作">${modes.map(([key, text, cls]) => `<button type="button" class="${cls}" data-disk-mode="${key}" aria-pressed="${form.mode === key}" onclick="setDiskMode(${jsArg(key)})" ${busy}>${text}</button>`).join('')}</span></div>`;
    if (form.mode === 'unmount') {
      return `<div class="disk-form">${modeBar}
        <div class="d-note">将卸载 <b>${esc(volume.mount_point)}</b>（盘上已有文件与文件系统保留；若有服务或终端进程正在使用该目录，将拒绝卸载并保持现状）。</div>
        ${volume.persistent ? `<div class="chk" style="margin-top:10px"><input id="diskRemoveFstab" type="checkbox" ${form.removeFstab ? 'checked' : ''} ${busy} onchange="diskState.form.removeFstab=this.checked;updateDiskSubmit()"><label for="diskRemoveFstab">同时取消开机自动挂载（从 /etc/fstab 移除）</label></div>` : ''}
        <div id="diskError" class="err-text" role="alert">${esc(form.error)}</div>
        <div class="dialog-actions"><button type="button" onclick="selectDisk(${jsArg(volume.device)})" ${busy}>取消</button><button type="button" id="diskSubmit" class="danger" onclick="submitDisk()"></button></div></div>`;
    }
    const reformat = form.mode === 'reformat';
    const suggested = (diskState.list.suggested || []).filter(p => p !== volume.mount_point);
    const total = volume.used !== undefined && volume.available !== undefined ? volume.used + volume.available : 0;
    return `<div class="disk-form">${modeBar}<div class="form-grid">
        <div class="f-wide"><label for="diskPoint">挂载目录 *</label><div class="f-inline"><input id="diskPoint" value="${esc(form.point)}" ${diskState.busy ? 'readonly' : ''} spellcheck="false" oninput="diskState.form.point=this.value.trim();updateDiskSubmit()">
            <button type="button" onclick="toggleDiskBrowse()" ${busy}>${form.browse ? '收起目录' : '选择目录'}</button></div>
          <div id="diskPointHint" class="f-hint"></div>
          <div class="disk-suggest" id="diskSuggestWrap"><button type="button" id="diskResetPoint" onclick="setDiskPoint(${jsArg(volume.mount_point)})" ${busy}>原目录 ${esc(volume.mount_point)}</button>${suggested.length ? `<span>常用：</span>${suggested.map(point => `<button type="button" onclick="setDiskPoint(${jsArg(point)})" ${busy}>${esc(point)}</button>`).join('')}` : ''}</div>
          ${form.browse ? diskBrowseHtml(form.browse) : ''}</div>
        ${reformat ? `<div><label for="diskFs">文件系统</label><select id="diskFs" onchange="diskState.form.fstype=this.value;updateDiskSubmit()" ${busy}>${(diskState.list.filesystems || []).map(name => `<option value="${esc(name)}" ${name === form.fstype ? 'selected' : ''}>${esc(name)}</option>`).join('')}</select></div>` : ''}
        <div class="f-wide"><div class="chk"><input id="diskPersistent" type="checkbox" ${form.persistent ? 'checked' : ''} ${busy} onchange="diskState.form.persistent=this.checked;updateDiskSubmit()"><label for="diskPersistent">开机自动挂载（写入 /etc/fstab）</label></div>
          <div id="diskPersistHint" class="f-hint"></div></div>
      </div>
      ${reformat ? `<div class="notice-bad"><b>${esc(volume.name)} 将被卸载并重新格式化（清空全部数据，无法恢复）</b>
        <div>当前挂载在 <b>${esc(volume.mount_point)}</b>（容量 ${fmtGB(volume.size)}${total ? `，已用 ${fmtGB(volume.used)}` : ''}${volume.fstype ? `，原文件系统 ${esc(volume.fstype)}` : ''}）。若有进程正在占用目录导致卸载失败，将立即中止且不会执行格式化。</div>
        <label class="remove-confirm" style="margin-top:8px">输入设备名 <b>${esc(volume.name)}</b> 确认<input id="diskConfirm" autocomplete="off" spellcheck="false" value="${esc(form.confirm)}" ${busy} oninput="diskState.form.confirm=this.value;updateDiskSubmit()"></label></div>` : ''}
      <div id="diskError" class="err-text" role="alert">${esc(form.error)}</div>
      <div class="dialog-actions"><button type="button" onclick="selectDisk(${jsArg(volume.device)})" ${busy}>取消</button><button type="button" id="diskSubmit" class="${reformat ? 'danger' : 'primary'}" onclick="submitDisk()"></button></div></div>`;
  }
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
      ${format ? `<div><label for="diskFs">文件系统</label><select id="diskFs" onchange="diskState.form.fstype=this.value" ${busy}>${(diskState.list.filesystems || []).map(name => `<option value="${esc(name)}" ${name === form.fstype ? 'selected' : ''}>${esc(name)}</option>`).join('')}</select></div>` : ''}
      <div class="chk"><input id="diskPersistent" type="checkbox" ${form.persistent || fixed ? 'checked' : ''} ${fixed ? 'disabled' : busy} onchange="diskState.form.persistent=this.checked"><label for="diskPersistent">开机自动挂载（写入 /etc/fstab）</label></div>
    </div>
    ${format ? `<div class="notice-bad"><b>${esc(volume.name)} 将被格式化</b><div>这块盘上没有检测到文件系统、分区表或其它数据签名。格式化后盘上内容无法恢复，请确认是 ${fmtGB(volume.size)} 的这一块。</div>
      <label class="remove-confirm" style="margin-top:8px">输入设备名 <b>${esc(volume.name)}</b> 确认<input id="diskConfirm" autocomplete="off" spellcheck="false" value="${esc(form.confirm)}" ${busy} oninput="diskState.form.confirm=this.value;updateDiskSubmit()"></label></div>` : ''}
    <div id="diskError" class="err-text" role="alert">${esc(form.error)}</div>
    <div class="dialog-actions"><button type="button" onclick="selectDisk(${jsArg(volume.device)})" ${busy}>取消</button><button type="button" id="diskSubmit" class="${format ? 'danger' : 'primary'}" onclick="submitDisk()"></button></div></div>`;
}

function setDiskPoint(point) { if (!diskState || diskState.busy || !diskState.form) return; diskState.form.point = point; diskState.form.error = ''; renderDisks(); }

function validDiskPoint(point, volume, mode) {
  if (!point || typeof point !== 'string' || point.length > 200 || point === '/') return false;
  if (!point.startsWith('/') || point.endsWith('/') || point.includes('//')) return false;
  if (/[\s"'\\#\x00-\x1f\x7f]/.test(point)) return false;
  const parts = point.split('/').slice(1);
  if (parts.some(seg => !seg || seg === '.' || seg === '..')) return false;
  if ((mode === 'remount' || mode === 'reformat') && volume && volume.mount_point && volume.mount_point !== '/' && point.startsWith(volume.mount_point + '/')) {
    return false;
  }
  return true;
}

function updateDiskSubmit() {
  const button = document.getElementById('diskSubmit'), state = diskState, volume = state && diskVolume(state.device), form = state && state.form;
  if (!button || !volume || !form) return;
  if (diskManagedMounted(volume)) {
    const mode = form.mode || 'remount', samePoint = form.point === volume.mount_point;
    const pointHint = document.getElementById('diskPointHint');
    if (pointHint) {
      if (form.point && form.point.startsWith(volume.mount_point + '/')) {
        pointHint.textContent = `新挂载目录不能位于当前挂载目录 ${volume.mount_point} 内部`;
      } else if (mode === 'remount') {
        pointHint.textContent = samePoint
          ? '目录不变：将在原目录重新挂载（恢复读写）并按勾选同步 /etc/fstab'
          : `将先卸载原目录 ${volume.mount_point} 再挂载到新目录（保留盘上数据；若有服务正在使用原目录会安全中止）`;
      } else if (mode === 'reformat') {
        pointHint.textContent = samePoint
          ? `将先卸载原目录 ${volume.mount_point}，重新格式化后再挂载回该目录`
          : `将先卸载原目录 ${volume.mount_point}，重新格式化后挂载到新目录（已有目录必须是空的）`;
      }
    }
    const resetBtn = document.getElementById('diskResetPoint'), suggestWrap = document.getElementById('diskSuggestWrap');
    if (resetBtn) resetBtn.hidden = samePoint;
    if (suggestWrap) {
      const hasSuggested = (state.list && state.list.suggested || []).some(p => p !== volume.mount_point);
      suggestWrap.hidden = samePoint && !hasSuggested;
    }
    const persistHint = document.getElementById('diskPersistHint');
    if (persistHint) {
      persistHint.textContent = volume.persistent && !form.persistent
        ? '将从 /etc/fstab 移除开机自动挂载'
        : (!volume.persistent && form.persistent ? '写入前自动备份 /etc/fstab（defaults,nofail，磁盘缺失不影响开机）' : '');
    }
    if (mode === 'unmount') {
      button.textContent = state.busy ? '正在卸载…' : `卸载 ${volume.mount_point}`;
      button.disabled = state.busy;
    } else if (mode === 'reformat') {
      button.textContent = state.busy ? '正在格式化并挂载…' : `卸载并格式化挂载到 ${form.point || '…'}`;
      button.disabled = state.busy || !validDiskPoint(form.point, volume, mode) || form.confirm !== volume.name || !form.fstype;
    } else {
      button.textContent = state.busy ? '正在处理…' : (samePoint ? `重新挂载 ${form.point}` : `改挂到 ${form.point || '…'}`);
      button.disabled = state.busy || !validDiskPoint(form.point, volume, mode);
    }
    return;
  }
  const format = volume.action === 'format';
  button.textContent = state.busy ? (format ? '正在格式化并挂载…' : '正在处理…') : volume.action === 'mount' ? `挂载到 ${form.point || '…'}` : (diskActionNames[volume.action] || '确认');
  button.disabled = state.busy || !volume.action || volume.action !== 'persist' && !validDiskPoint(form.point, volume, volume.action) || format && (form.confirm !== volume.name || !form.fstype);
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

function diskResultMessage(action, volume, result) {
  const prev = result.previous_point || volume.mount_point || '';
  let msg;
  if (action === 'unmount' || result.unmounted) {
    msg = `${result.device} 已卸载 ${prev}${volume.persistent ? (result.persistent ? '（保留 /etc/fstab 配置）' : '，并已移除开机自动挂载') : ''}`;
  } else if (action === 'remount') {
    const autoText = result.persistent ? '，重启后自动挂载' : (volume.persistent ? '，并已取消开机自动挂载' : '');
    msg = prev && prev !== result.mount_point
      ? `${result.device} 已从 ${prev} 改挂到 ${result.mount_point}${autoText}`
      : `${result.device} 已在 ${result.mount_point} 重新挂载${autoText}`;
  } else if (action === 'reformat') {
    const autoText = result.persistent ? '，重启后自动挂载' : (volume.persistent ? '，并已移除原开机自动挂载' : '');
    msg = `${result.device} 已重新格式化为 ${result.fstype} 并挂载到 ${result.mount_point}${prev && prev !== result.mount_point ? `（原目录 ${prev}）` : ''}${autoText}`;
  } else if (action === 'persist') {
    msg = `${result.mount_point} 已设为开机自动挂载`;
  } else {
    msg = `${result.formatted ? '已格式化为 ' + result.fstype + '，' : ''}${result.device} 已挂载到 ${result.mount_point}${result.persistent ? '，重启后自动挂载' : ''}`;
  }
  return msg + (result.warning ? '。' + result.warning : '');
}

async function submitDisk() {
  const state = diskState, volume = state && diskVolume(state.device), form = state && state.form;
  if (!volume || !form || state.busy || document.getElementById('diskSubmit').disabled) return;
  const action = diskManagedMounted(volume) ? (form.mode || 'remount') : volume.action;
  const payload = { device: volume.device, size: volume.size, uuid: volume.uuid || '', action };
  if (action === 'unmount') {
    payload.persistent = volume.persistent ? !form.removeFstab : false;
  } else if (action !== 'persist') {
    Object.assign(payload, { mount_point: form.point, persistent: form.persistent });
  }
  if (action === 'format' || action === 'reformat') {
    Object.assign(payload, { fstype: form.fstype, confirm: form.confirm });
  }
  state.busy = true; state.noticeError = ''; form.error = ''; form.browse = null; renderDisks();
  try {
    const result = await api('POST', `/api/nodes/${encodeURIComponent(state.node)}/disks/mount`, payload);
    state.busy = false; state.device = ''; state.form = null;
    state.message = diskResultMessage(action, volume, result);
    toast(state.message, !!result.warning && result.persistent !== !!payload.persistent);
    await loadDisks();
    if (selId === state.node) pollSysInfo();
  } catch (e) {
    state.busy = false; form.error = e.message;
    toast('磁盘操作失败：' + e.message, true);
    // The volume may have changed (for instance, formatted but not mounted).
    await loadDisks(true);
    if (diskDrawerOpen(state)) renderDisks();
  }
}
