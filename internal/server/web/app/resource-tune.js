// ---- 资源使用率：把整机 CPU / 内存 / 硬盘使用率补到目标值（仅超级管理员）----
let resourceTuneState = null;
const resourceTuneMax = 85;
const resourceTuneTabs = { cpu: 'CPU', memory: '内存', disk: '硬盘' };
const resourceTunePresets = { cpu: [[25, 35], [35, 50], [50, 65]], memory: [[30, 40], [40, 55], [55, 70]] };
const resourceTuneDurations = [[0, '本次运行持续（重启后自动归零）'], [30, '30 分钟'], [60, '1 小时'], [240, '4 小时'], [720, '12 小时'], [1440, '24 小时']];

function openResourceTune(tab) {
  if (myRole !== 'admin') return;
  const node = nodes.find(n => n.id === selId);
  if (!node) return;
  if (!node.online) { toast('该机器 Agent 离线，重新上线后再操作', true); return; }
  if (!node.resource_tune) { toast('该机器 Agent 版本较旧，请先升级 Agent', true); return; }
  closeResourceTune();
  const state = resourceTuneState = { node: node.id, tab: resourceTuneTabs[tab] ? tab : 'cpu', status: null, form: null, error: '', busy: false, reading: false, timer: null };
  document.getElementById('resourceTuneTitle').textContent = '资源使用率 · ' + (node.label || node.name);
  openDrawer('resourceTuneDrawer');
  renderResourceTune();
  loadResourceTune();
  state.timer = setInterval(() => { if (resourceTuneOpen(state)) loadResourceTune(); else clearInterval(state.timer); }, 2000);
}

function closeResourceTune() {
  if (!resourceTuneState) return;
  clearInterval(resourceTuneState.timer);
  resourceTuneState = null;
  document.getElementById('resourceTuneBody').innerHTML = '';
}

function resourceTuneOpen(state) { return !!state && resourceTuneState === state && document.getElementById('resourceTuneDrawer').classList.contains('open'); }
function resourceTuneURL(state) { return `/api/nodes/${encodeURIComponent(state.node)}/resource-tune`; }

async function loadResourceTune() {
  const state = resourceTuneState;
  if (!state || state.busy || state.reading) return;
  state.reading = true;
  try {
    const status = await api('GET', resourceTuneURL(state));
    if (state.busy) return; // a change went out meanwhile and brings its own reply
    state.status = status;
    state.error = '';
  } catch (e) { state.error = e.message; }
  finally { state.reading = false; }
  if (!resourceTuneOpen(state)) return;
  if (state.status && !state.form) { state.form = resourceTuneForm(state.status); renderResourceTune(); }
  else renderResourceTuneStatus();
}

function resourceTuneMounts(status) { return (Array.isArray(status.mounts) ? status.mounts : []).filter(m => m && m.path); }
function resourceTunePercent(mount) { const room = mount.used + mount.available; return room > 0 ? mount.used / room * 100 : 0; }

function resourceTunePathWithin(path, mountPath) {
  if (!path || !mountPath) return false;
  const win = /^[a-z]:([\\/]|$)/i.test(mountPath);
  const norm = s => win ? s.replace(/\//g, '\\').toLowerCase() : s;
  const p = norm(path).replace(/[\\/]+$/, ''), m = norm(mountPath).replace(/[\\/]+$/, '');
  if (!m) return path[0] === '/' || path[0] === '\\';
  return p === m || (p.startsWith(m) && (p[m.length] === '/' || p[m.length] === '\\'));
}

function resourceTuneMountFor(status, path) {
  const mounts = resourceTuneMounts(status);
  return mounts.find(m => m.path === path)
    || mounts.filter(m => resourceTunePathWithin(path, m.path))
        .sort((a, b) => b.path.replace(/[\\/]+$/, '').length - a.path.replace(/[\\/]+$/, '').length)[0];
}

// 优先数据盘：除系统盘外可用空间最大的挂载点。
function resourceTuneDefaultMount(status) {
  const mounts = resourceTuneMounts(status), data = mounts.filter(m => m.path !== '/' && !/^c:[\\/]?$/i.test(m.path));
  return (data.length ? data : mounts).reduce((best, m) => !best || m.available > best.available ? m : best, null)?.path || '';
}

function resourceTuneForm(status) {
  const range = (value, min, max) => value && value.enabled ? { enabled: true, min: value.min_percent, max: value.max_percent } : { enabled: false, min, max };
  const disk = status.disk || {}, minutes = status.duration_minutes || 0, known = resourceTuneDurations.some(([value]) => value === minutes);
  return {
    cpu: range(status.cpu, 30, 45), memory: range(status.memory, 35, 50),
    disk: disk.enabled ? { enabled: true, path: disk.path, target: disk.target_percent } : { enabled: false, path: resourceTuneDefaultMount(status), target: 60 },
    duration: known ? String(minutes) : 'custom', minutes: known ? 120 : minutes,
  };
}

function resourceTuneLeft(status) {
  if (!status.active) return '当前未启用，机器使用率均为真实负载。';
  if (!(status.remaining_sec > 0)) return '持续到手动关闭，或 Agent、机器重启。';
  const minutes = Math.ceil(status.remaining_sec / 60), h = Math.floor(minutes / 60), m = minutes % 60;
  return `剩余 ${h ? h + ' 小时 ' : ''}${h && !m ? '' : m + ' 分钟'}，到期自动关闭并清理占位文件。`;
}

function resourceTuneStatusHtml(state) {
  const status = state.status;
  if (!status) return state.error ? `<div class="notice-bad">读取失败：${esc(state.error)}</div>` : '<div class="d-note">正在读取…</div>';
  const card = (name, value, notes) => `<div data-tune-card="${name}"><span>${resourceTuneTabs[name]}</span><b>${value}</b>${notes.filter(Boolean).map(note => `<small>${note}</small>`).join('')}</div>`;
  const percent = value => value.toFixed(1) + '%', goal = value => value > 0 ? '当前目标 ' + percent(value) : '';
  const cpu = status.cpu && status.cpu.enabled, memory = status.memory && status.memory.enabled, disk = status.disk && status.disk.enabled;
  const path = disk ? status.disk.path : state.form ? state.form.disk.path : '';
  const mount = resourceTuneMountFor(status, path);
  const bytes = status.self_disk_bytes || 0;
  return `<div class="tune-summary">
    ${card('cpu', status.cpu_percent >= 0 ? percent(status.cpu_percent) : '-', cpu ? ['补差 +' + percent(status.self_cpu_percent || 0), goal(status.current_cpu_target)] : ['未启用'])}
    ${card('memory', status.mem_total ? percent(status.mem_used / status.mem_total * 100) : '-', memory || status.self_mem_bytes ? ['补差 ' + (status.self_mem_bytes ? fmtGB(status.self_mem_bytes) : '0 GB'), goal(status.current_mem_target)] : ['未启用'])}
    ${card('disk', mount ? percent(resourceTunePercent(mount)) : '-', [mount ? esc(path) : '', disk || bytes ? '占位 ' + (bytes ? fmtGB(bytes) : '0 GB') : '未启用', status.disk_busy ? '后台写入中…' : ''])}
  </div>
  <div class="tune-left">${esc(resourceTuneLeft(status))}</div>
  ${status.disk_error ? `<div class="notice-bad">硬盘：${esc(status.disk_error)}</div>` : ''}
  ${state.error ? `<div class="notice-bad">读取失败，显示的是上次结果：${esc(state.error)}</div>` : ''}`;
}

function renderResourceTuneStatus() {
  const state = resourceTuneState;
  if (!state) return;
  const box = document.getElementById('resourceTuneStatus');
  if (box && !selectingIn(box)) box.innerHTML = resourceTuneStatusHtml(state);
  if (!state.status) return;
  document.querySelectorAll('#resourceTuneBody [data-tune-tab]').forEach(btn => {
    const key = btn.dataset.tuneTab, on = !!(state.status[key] && state.status[key].enabled), dot = btn.querySelector('.tab-dot');
    if (on && !dot) btn.insertAdjacentHTML('beforeend', '<span class="tab-dot running" title="已启用"></span>');
    else if (!on && dot) dot.remove();
  });
}

function resourceTuneRangeHtml(tab, form) {
  const name = resourceTuneTabs[tab], field = (key, label) => `<div><label for="tune_${tab}_${key}">${label}（%）</label><input id="tune_${tab}_${key}" type="number" min="1" max="${resourceTuneMax}" step="1" value="${esc(form[key])}" oninput="resourceTuneInput('${tab}','${key}',this.value)"></div>`;
  const note = tab === 'cpu'
    ? '数值是整机总使用率，包含业务本身。Agent 每秒测量一次，只补业务没用到的差额；业务升高到目标时 1 秒内停止补差。'
    : '数值是整机总使用率，包含业务本身。Agent 只补差额，业务内存升高时立即归还；始终给系统留出总内存的 10%（不少于 512 MB），因此可能达不到较高的目标。';
  return `<div class="form-grid"><div class="chk f-wide"><input id="tune_${tab}_enabled" type="checkbox" ${form.enabled ? 'checked' : ''} onchange="resourceTuneInput('${tab}','enabled',this.checked)"><label for="tune_${tab}_enabled">启用${tab === 'cpu' ? ' CPU ' : name}调节</label></div>${field('min', '最低')}${field('max', '最高')}</div>
    <div class="tune-presets">快捷：${resourceTunePresets[tab].map(([min, max]) => `<button type="button" onclick="resourceTunePreset('${tab}',${min},${max})">${min}%~${max}%</button>`).join('')}</div>
    <div class="d-note">使用率在最低和最高之间缓慢变化，两者相同则保持不变。${note}</div>`;
}

function resourceTuneDiskHtml(state) {
  const form = state.form.disk, mounts = resourceTuneMounts(state.status), list = mounts.some(m => m.path === form.path) || !form.path ? mounts : [{ path: form.path }, ...mounts];
  const option = m => `<option value="${esc(m.path)}" ${m.path === form.path ? 'selected' : ''}>${esc(m.path)}${m.total ? ` · 已用 ${fmtGB(m.used)} / ${fmtGB(m.used + m.available)}（${resourceTunePercent(m).toFixed(0)}%）` : ''}</option>`;
  return `<div class="form-grid"><div class="chk f-wide"><input id="tune_disk_enabled" type="checkbox" ${form.enabled ? 'checked' : ''} onchange="resourceTuneInput('disk','enabled',this.checked)"><label for="tune_disk_enabled">启用硬盘调节</label></div>
    <div><label for="tune_disk_path">挂载点</label><select id="tune_disk_path" onchange="resourceTuneInput('disk','path',this.value)">${list.map(option).join('') || '<option value="">没有可用的本地磁盘分区</option>'}</select></div>
    <div><label for="tune_disk_target">目标使用率（%）</label><input id="tune_disk_target" type="number" min="1" max="${resourceTuneMax}" step="1" value="${esc(form.target)}" oninput="resourceTuneInput('disk','target',this.value)"></div></div>
    <div class="d-note">在挂载点下的隐藏目录 .jp_res_cache 中生成一个占位文件，业务数据增长时自动缩小。始终留出分区的 10%（不少于 2 GB）可用空间，因此较小或较满的分区可能不会占位。Linux 通常立即完成，其他情况在后台写入，大文件需要较长时间。</div>`;
}

function renderResourceTune() {
  const state = resourceTuneState, body = document.getElementById('resourceTuneBody');
  if (!state || !body) return;
  const form = state.form, busy = state.busy ? 'disabled' : '';
  const status = `<div id="resourceTuneStatus" role="status">${resourceTuneStatusHtml(state)}</div>`;
  if (!form) { body.innerHTML = status; return; }
  body.innerHTML = `${status}
    <div class="page-tabs" role="tablist" aria-label="资源">${Object.entries(resourceTuneTabs).map(([key, label]) => `<button type="button" role="tab" data-tune-tab="${key}" aria-selected="${key === state.tab}" onclick="setResourceTuneTab('${key}')">${label}${state.status[key] && state.status[key].enabled ? '<span class="tab-dot running" title="已启用"></span>' : ''}</button>`).join('')}</div>
    <div id="resourceTuneForm">${state.tab === 'disk' ? resourceTuneDiskHtml(state) : resourceTuneRangeHtml(state.tab, form[state.tab])}</div>
    <div class="form-grid tune-duration"><div><label for="tune_duration">生效时长（CPU、内存、硬盘共用）</label><select id="tune_duration" onchange="resourceTuneDuration(this.value)">${resourceTuneDurations.map(([value, label]) => `<option value="${value}" ${form.duration === String(value) ? 'selected' : ''}>${label}</option>`).join('')}<option value="custom" ${form.duration === 'custom' ? 'selected' : ''}>自定义分钟</option></select></div>
      <div id="tune_minutes_box" ${form.duration === 'custom' ? '' : 'hidden'}><label for="tune_minutes">分钟数（1～43200）</label><input id="tune_minutes" type="number" min="1" max="43200" step="1" value="${esc(form.minutes)}" oninput="resourceTuneState.form.minutes=this.value"></div></div>
    <div class="responsive-toolbar"><button type="button" id="resourceTuneApply" class="primary" onclick="applyResourceTune()" ${busy}>应用设置</button><button type="button" id="resourceTuneReset" class="danger" onclick="resetResourceTune()" ${busy}>全部归零</button></div>
    <div class="d-note" style="margin-top:8px">每次应用都重新计时。Agent 或机器重启后全部归零，不会自动恢复。</div>`;
}

function setResourceTuneTab(tab) {
  if (!resourceTuneState) return;
  resourceTuneState.tab = tab;
  renderResourceTune();
}

function resourceTuneInput(tab, key, value) {
  if (!resourceTuneState) return;
  resourceTuneState.form[tab][key] = value;
  if (key === 'path') renderResourceTuneStatus();
}

function resourceTunePreset(tab, min, max) {
  if (!resourceTuneState) return;
  Object.assign(resourceTuneState.form[tab], { enabled: true, min, max });
  renderResourceTune();
}

function resourceTuneDuration(value) {
  if (!resourceTuneState) return;
  resourceTuneState.form.duration = value;
  document.getElementById('tune_minutes_box').hidden = value !== 'custom';
}

// Checks what is turned on; a mistake opens the tab it is on.
function resourceTunePayload(form) {
  const fail = (tab, message) => { const error = new Error(message); error.tab = tab; throw error; };
  const percent = (tab, value, label) => {
    const number = String(value).trim() === '' ? NaN : Number(value);
    if (!(number >= 1 && number <= resourceTuneMax)) fail(tab, `${label}必须在 1～${resourceTuneMax}% 之间`);
    return number;
  };
  const range = tab => {
    if (!form[tab].enabled) return { enabled: false, min_percent: 0, max_percent: 0 };
    const min = percent(tab, form[tab].min, resourceTuneTabs[tab] + '最低使用率'), max = percent(tab, form[tab].max, resourceTuneTabs[tab] + '最高使用率');
    if (min > max) fail(tab, resourceTuneTabs[tab] + '最低使用率不能大于最高使用率');
    return { enabled: true, min_percent: min, max_percent: max };
  };
  const payload = { cpu: range('cpu'), memory: range('memory'), disk: { enabled: false, path: '', target_percent: 0 }, duration_minutes: 0 };
  if (form.disk.enabled) {
    if (!form.disk.path) fail('disk', '请选择硬盘挂载点');
    payload.disk = { enabled: true, path: form.disk.path, target_percent: percent('disk', form.disk.target, '硬盘目标使用率') };
  }
  const minutes = Number(form.duration === 'custom' ? form.minutes || NaN : form.duration);
  if (!Number.isInteger(minutes) || minutes < (form.duration === 'custom' ? 1 : 0) || minutes > 43200) fail('', '自定义时长必须是 1～43200 的整数分钟');
  payload.duration_minutes = minutes;
  return payload;
}

async function applyResourceTune() {
  const state = resourceTuneState;
  if (!state || !state.form || state.busy) return;
  let payload;
  try { payload = resourceTunePayload(state.form); }
  catch (e) { if (e.tab) setResourceTuneTab(e.tab); toast(e.message, true); return; }
  await sendResourceTune(state, payload, payload.cpu.enabled || payload.memory.enabled || payload.disk.enabled ? '已应用，使用率会逐步到达目标' : '已全部关闭');
}

async function resetResourceTune() {
  const state = resourceTuneState;
  if (!state || state.busy) return;
  const off = { enabled: false, min_percent: 0, max_percent: 0 };
  await sendResourceTune(state, { cpu: off, memory: off, disk: { enabled: false, path: '', target_percent: 0 }, duration_minutes: 0 }, '已全部归零并清理占位文件');
}

async function sendResourceTune(state, payload, done) {
  state.busy = true;
  renderResourceTune();
  let sent = false;
  try {
    state.status = await api('POST', resourceTuneURL(state), payload);
    state.error = '';
    state.form = resourceTuneForm(state.status);
    sent = true;
  } catch (e) { toast(e.message, true); }
  finally { state.busy = false; }
  if (sent) toast(done);
  if (!resourceTuneOpen(state)) return;
  renderResourceTune();
  if (sent) pollSysInfo(); else loadResourceTune();
}
