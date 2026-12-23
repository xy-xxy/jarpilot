// ---- 机器信息栏（节点页常驻，默认 3 秒采集）----
let siTimer = null, siBusyNode = '', siRequest = 0, machineRefreshNode = '', machineRefreshSeq = 0;

async function refreshSelectedMachine() {
  if (!selId || machineRefreshNode === selId) return;
  const nodeId = selId, button = document.getElementById('siRefreshBtn'), ticket = ++machineRefreshSeq;
  machineRefreshNode = nodeId;
  if (button) { button.disabled = true; button.textContent = '刷新中…'; }
  try {
    const [services] = await Promise.allSettled([
      api('GET', `/api/nodes/${encodeURIComponent(nodeId)}/services`),
      pollSysInfo(),
    ]);
    if (services.status === 'rejected') { toast('刷新服务状态失败: ' + services.reason.message, true); return; }
    if (selId !== nodeId) return;
    const node = nodes.find(item => item.id === nodeId);
    if (node) node.services = services.value;
    renderNodes(); renderMain();
    await refresh(true);
  } finally {
    if (ticket === machineRefreshSeq) machineRefreshNode = '';
    if (selId === nodeId && button === document.getElementById('siRefreshBtn')) {
      button.disabled = false; button.textContent = '刷新';
    }
  }
}

function fmtGB(n) {
  if (!n) return '-';
  if (n >= 1099511627776) return (n / 1099511627776).toFixed(1) + ' TB';
  if (n >= 1073741824) return (n / 1073741824).toFixed(1) + ' GB';
  return (n / 1048576).toFixed(0) + ' MB';
}

function fmtUpDays(sec) {
  if (sec == null || sec < 0) return '-';
  const d = Math.floor(sec / 86400), h = Math.floor(sec % 86400 / 3600), m = Math.floor(sec % 3600 / 60);
  return (d ? d + ' 天 ' : '') + h + ' 小时 ' + m + ' 分';
}

function siMs() {
  try {
    const v = localStorage.getItem('jp_si_ms');
    return v === null ? 3000 : (parseInt(v, 10) || 0);
  } catch (e) { return 3000; }
}

function applySiTimer() {
  if (siTimer) { clearInterval(siTimer); siTimer = null; }
  const ms = siMs();
  if (ms > 0) siTimer = setInterval(() => { if (!selectingIn(document.getElementById('siData'))) pollSysInfo(true); }, ms);
}

function siChanged() {
  const ms = parseInt(document.getElementById('siSel').value, 10);
  try { localStorage.setItem('jp_si_ms', ms); } catch (e) {}
  applySiTimer();
  if (ms > 0) pollSysInfo();
}

function initSiBar() {
  const sel = document.getElementById('siSel');
  if (!sel) return;
  const ms = siMs();
  if ([...sel.options].some(o => parseInt(o.value, 10) === ms)) sel.value = String(ms);
  applySiTimer();
  pollSysInfo();
}

// 阈值语义色：≥90% 红、≥75% 琥珀、其余主题蓝；数字常显，颜色只是辅助通道
function meterColor(p) { return p >= 90 ? 'var(--bad)' : p >= 75 ? 'var(--warn)' : 'var(--accent)'; }

// Until the first reading arrives, the tiles are drawn empty at their full
// size, so the page below does not jump down when they fill in.
const serverInfoTiles = ['CPU', '内存', '物理磁盘', '磁盘 I/O', '网络', '机器连接', '系统信息'];
const machineInfoTiles = ['CPU', '内存', '物理磁盘', '磁盘 I/O', '网络', '受管服务', '系统信息'];
function infoTilesSkeleton(labels, text) {
  return `<span class="sr-only">${esc(text)}</span>` + labels.map(label => `<div class="sit sit-skeleton" aria-hidden="true"><div class="sit-l">${esc(label)}</div><div class="sit-v"><span class="skel skel-lg"></span><span class="skel"></span><span class="skel skel-short"></span></div></div>`).join('');
}

function siTile(label, valueHtml, pct, extraClass = '') {
  const meter = pct == null ? '' :
    `<div class="sit-m"><span style="width:${Math.min(100, Math.max(0, pct)).toFixed(0)}%;background:${meterColor(pct)}"></span></div>`;
  return `<div class="sit ${extraClass}"><div class="sit-l">${label}</div><div class="sit-v">${valueHtml}</div>${meter}</div>`;
}

function cpuTile(info) {
  const known = info.cpu_percent != null && info.cpu_percent >= 0;
  return siTile(typeof myRole !== 'undefined' && myRole === 'admin' ? '<span data-res-tune="cpu">CPU</span>' : 'CPU', `<span class="cpu-summary"><b>${known ? info.cpu_percent.toFixed(1) + '%' : '-'}</b><span class="lbl">${info.num_cpu} 核</span></span>${cpuLoadLine(info)}${cpuCoreBars(info)}`, null);
}

// Windows 没有负载指标，旧 Agent 也不上报，这两种情况整行不显示。
function cpuLoadLine(info) {
  const load = Array.isArray(info.load) ? info.load : [];
  if (load.length !== 3 || !load.every(Number.isFinite)) return '';
  const ratio = info.num_cpu ? load[0] / info.num_cpu : 0;
  return `<span class="sit-note${ratio >= 2 ? ' err-text' : ratio >= 1 ? ' warn-text' : ''}" title="最近 1 / 5 / 15 分钟的平均负载；长时间超过核心数 ${info.num_cpu} 表示任务在排队">负载 ${load.map(value => value.toFixed(value >= 100 ? 0 : value >= 10 ? 1 : 2)).join(' · ')}</span>`;
}

function cpuCoreBars(info) {
  const cores = Array.isArray(info.cpu_cores) ? info.cpu_cores : [];
  if (!cores.length) return '<span class="cpu-core-note">每核数据不可用</span>';
  const width = Math.max(120, cores.length * 3), step = width / cores.length, barWidth = Math.max(.7, step - .8);
  const bars = cores.map((value, index) => {
    const percent = Math.max(0, Math.min(100, Number(value) || 0));
    const height = Math.max(1, percent / 100 * 37);
    return `<rect x="${(index * step).toFixed(2)}" y="${(39-height).toFixed(2)}" width="${barWidth.toFixed(2)}" height="${height.toFixed(2)}" rx=".5" fill="${meterColor(percent)}"><title>核心 ${index}: ${percent.toFixed(1)}%</title></rect>`;
  }).join('');
  return `<svg class="cpu-core-chart" viewBox="0 0 ${width} 40" preserveAspectRatio="none" role="img" aria-label="${cores.length} 个逻辑核心的 CPU 使用率柱图">${bars}</svg>`;
}

function memoryMiniView(info) {
  if (!info.mem_total) return '<b>内存容量不可用</b>';
  const used = Math.max(0, Math.min(info.mem_total, info.mem_used || 0));
  const percent = used / info.mem_total * 100;
  return `<span class="cpu-summary"><b>${percent.toFixed(1)}%</b><span class="lbl">可用 ${fmtGB(info.mem_total - used)}</span></span><div class="memory-inline"><div class="memory-ring" style="--memory-used:${percent.toFixed(1)}%" role="img" aria-label="内存已使用 ${percent.toFixed(1)}%"><span></span></div><div class="memory-amounts"><span>已用：${fmtGB(used)}</span><span>总计：${fmtGB(info.mem_total)}</span>${memorySwapLine(info)}</div></div>`;
}

// Linux / macOS 是交换分区；Windows 是提交内存（物理内存加页面文件），接近上限时程序会申请不到内存。
function memorySwapLine(info) {
  const commit = !info.swap_total && info.commit_total > 0, total = commit ? info.commit_total : info.swap_total, used = Math.max(0, (commit ? info.commit_used : info.swap_used) || 0);
  if (!(total > 0)) return '';
  const percent = used / total * 100, limits = commit ? [80, 90] : [50, 80];
  const name = commit ? '提交' : '交换', title = commit ? '已提交的内存 / 上限（物理内存加页面文件）' : '已用的交换分区 / 总量；持续增长说明内存不够';
  return `<span class="${percent >= limits[1] ? 'err-text' : percent >= limits[0] ? 'warn-text' : ''}" title="${title}：${used ? fmtGB(used) : '0'} / ${fmtGB(total)}">${name}：${used ? fmtGB(used) : '0'}</span>`;
}

// 各挂载点的占用，最满的在前；文件数（inode）比空间更紧张时按文件数算。
function mountUsageList(info) {
  return (Array.isArray(info.mounts) ? info.mounts : []).map(mount => {
    // 与 df 一样向上取整
    const room = (mount.used || 0) + (mount.available || 0), space = room > 0 ? Math.ceil(mount.used / room * 100) : 0, inode = Math.ceil(mount.inode_percent || 0);
    return { path: String(mount.path || ''), used: mount.used || 0, room, space, inode, byInode: inode > space, percent: Math.max(space, inode) };
  }).filter(mount => mount.path && mount.room > 0).sort((a, b) => b.percent - a.percent);
}

function mountUsageText(mount) {
  return `${mount.path}  ${mount.space}%（${fmtGB(mount.used)} / ${fmtGB(mount.room)}${mount.inode >= 50 ? '，文件数 ' + mount.inode + '%' : ''}）`;
}

// 整盘总量看不出某个分区快满，这一行给出占用最高的挂载点。
function fullestMountLine(info) {
  const list = mountUsageList(info);
  if (!list.length) return '';
  const top = list[0], title = list.map(mountUsageText).join('\n');
  return `<span class="sit-note sit-mount${top.percent >= 90 ? ' err-text' : top.percent >= 75 ? ' warn-text' : ''}" title="${esc('各挂载点占用，最满的在前\n' + title)}"><span class="sit-mount-path">最满 ${esc(top.path)}</span><b>${top.byInode ? '文件数 ' : ''}${top.percent}%</b></span>`;
}

function physicalDisksInline(info) {
  const disks = Array.isArray(info.physical_disks) ? info.physical_disks.filter(item => item && item.size > 0) : [];
  if (!disks.length) return '<span class="cpu-core-note">物理磁盘数据不可用</span>';
  return `<div class="physical-disks-inline" title="蓝色表示已用空间占物理盘总容量的比例；仅统计能明确归属到此盘的文件系统"><div class="physical-disk-items">${disks.map(item => {
    const known = typeof item.used === 'number' && Number.isFinite(item.used) && item.used >= 0;
    const used = known ? Math.min(item.used, item.size) : 0;
    return `<div class="physical-disk-row"><div class="physical-disk-row-head"><strong title="${esc(item.name)}">${esc(item.name)}</strong><span title="已用 / 总容量">${known ? item.used === 0 ? '0 B' : fmtGB(item.used) : '已用不可用'} / ${fmtGB(item.size)}</span></div><div class="physical-disk-track"><span style="width:${(used/item.size*100).toFixed(1)}%"></span></div></div>`;
  }).join('')}</div></div>`;
}

function systemInfoTile(info) {
  const name = info.os_name || ({windows:'Windows',linux:'Linux',darwin:'macOS'}[info.os] || info.os || '系统信息');
  const version = info.os_version ? '版本 ' + info.os_version : '';
  const bits = info.os_bits ? info.os_bits + ' 位' : '';
  const detail = [version, bits].filter(Boolean).join(' · ');
  const kernel = info.kernel_version ? '内核 ' + info.kernel_version : '';
  const title = [name, detail, kernel].filter(Boolean).join(' · ');
  return `<div class="system-card" title="${esc(title)}"><span class="system-name">${esc(name)}</span>${detail ? `<span class="system-detail">${esc(detail)}</span>` : ''}${kernel ? `<span class="system-detail">${esc(kernel)}</span>` : ''}${clockOffsetLine(info)}<span class="system-uptime">运行 ${esc(fmtUpDays(info.uptime_sec))}</span></div>`;
}

function clockOffsetLine(info) {
  const ms = info.clock_offset_ms;
  if (!Number.isFinite(ms)) return '';
  const seconds = Math.abs(ms) / 1000;
  if (seconds < 2) return '<span class="system-detail" title="机器时间与控制端相差不到 2 秒">时间与控制端一致</span>';
  const text = seconds < 60 ? seconds.toFixed(0) + ' 秒' : seconds < 3600 ? Math.floor(seconds / 60) + ' 分 ' + Math.floor(seconds % 60) + ' 秒' : seconds < 86400 ? (seconds / 3600).toFixed(1) + ' 小时' : (seconds / 86400).toFixed(1) + ' 天';
  return `<span class="system-detail${seconds >= 60 ? ' err-text' : seconds >= 5 ? ' warn-text' : ''}" title="机器时间与控制端不一致会影响登录、证书和日志排查；可用“机器操作 → 同步时间/时区”校正">比控制端${ms > 0 ? '快' : '慢'} ${text}</span>`;
}

const serviceMetricHistory = new Map();
const machineMetricHistory = new Map();
function rememberMachineMetrics(nodeID, info) {
  if (!nodeID) return;
  let samples = machineMetricHistory.get(nodeID);
  if (!samples) { samples = []; machineMetricHistory.set(nodeID, samples); }
  samples.push({
    diskRead: info.disk_io?.sampled ? info.disk_io.read_bps : null,
    diskWrite: info.disk_io?.sampled ? info.disk_io.write_bps : null,
    netReceive: info.network_io?.sampled ? info.network_io.receive_bps : null,
    netSend: info.network_io?.sampled ? info.network_io.send_bps : null
  });
  if (samples.length > 20) samples.shift();
  if (machineMetricHistory.size > 100) machineMetricHistory.delete(machineMetricHistory.keys().next().value);
}

function metricPairSpark(points, first, second, secondColor, label) {
  const values = (points || []).filter(point => Number.isFinite(point[first]) && Number.isFinite(point[second]));
  if (values.length < 2) return '<span class="metric-mini-placeholder">积累趋势中…</span>';
  const max = Math.max(1, ...values.flatMap(point => [point[first], point[second]]));
  const line = field => values.map((point, index) => `${(index * 90 / (values.length - 1)).toFixed(1)},${(19 - Math.max(0, point[field]) / max * 17).toFixed(1)}`).join(' ');
  return `<svg class="metric-mini-chart" viewBox="0 0 92 21" preserveAspectRatio="none" role="img" aria-label="${label}最近采样趋势"><polyline points="${line(first)}" fill="none" stroke="var(--accent)" stroke-width="1.7" stroke-linejoin="round"/><polyline points="${line(second)}" fill="none" stroke="${secondColor}" stroke-width="1.7" stroke-linejoin="round"/></svg>`;
}
function rememberServiceMetrics(nodeList) {
  for (const node of nodeList || []) {
    if (!node.online) continue;
    const stamp = node.last_seen || Date.now();
    for (const service of node.services || []) {
      if (!service.pid) continue;
      const key = node.id + '\u0000' + service.name;
      let history = serviceMetricHistory.get(key);
      if (!history || history.pid !== service.pid) history = {pid:service.pid, stamp:null, points:[]};
      if (history.stamp !== stamp) {
        history.stamp = stamp;
        history.points.push({cpu:Number.isFinite(service.cpu_percent) ? service.cpu_percent : null, mem:service.mem_rss || 0});
        if (history.points.length > 20) history.points.shift();
      }
      serviceMetricHistory.set(key, history);
    }
  }
}

function metricSpark(points, field, color) {
  const values = points.map(point => point[field]).filter(value => Number.isFinite(value));
  if (values.length < 2) return '';
  const min = field === 'cpu' ? 0 : Math.min(...values), max = Math.max(...values, min + 1);
  const data = values.map((value, index) => `${(index * 58 / Math.max(1, values.length - 1)).toFixed(1)},${(16 - (value - min) / (max - min) * 14).toFixed(1)}`).join(' ');
  return `<svg class="metric-spark" viewBox="0 0 60 18" preserveAspectRatio="none" aria-hidden="true"><polyline points="${data}" fill="none" stroke="${color}" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>`;
}

function renderServiceMetrics(node) {
  const box = document.getElementById('serviceMetricList');
  if (!box) return;
  if (!node.online) { box.textContent = '节点离线'; return; }
  const running = (node.services || []).filter(service => service.pid).sort((a, b) => (b.cpu_percent || 0) - (a.cpu_percent || 0) || (b.mem_rss || 0) - (a.mem_rss || 0));
  if (!running.length) { box.textContent = '暂无运行中的受管服务'; return; }
  box.innerHTML = '<div class="service-metric-line metric-header"><span>服务</span><span>CPU</span><span>常驻内存</span></div>' + running.map(service => {
    const history = serviceMetricHistory.get(node.id + '\u0000' + service.name)?.points || [];
    const cpu = Number.isFinite(service.cpu_percent) ? service.cpu_percent.toFixed(1) + '%' : '采样中';
    return `<div class="service-metric-line"><span class="metric-name" title="${esc(service.name)}">${esc(service.label || service.name)}</span><span class="metric-value" title="CPU 占用：按单个核心计算，可能超过 100%"><span class="metric-number">${cpu}</span>${metricSpark(history, 'cpu', 'var(--accent)')}</span><span class="metric-value"><span class="metric-number">${fmtGB(service.mem_rss)}</span>${metricSpark(history, 'mem', 'var(--ok)')}</span></div>`;
  }).join('');
}

function serviceMetricTile(node) {
  const running = (node?.services || []).filter(service => service.pid);
  const top = running.slice().sort((a, b) => (b.cpu_percent || 0) - (a.cpu_percent || 0))[0];
  const problems = node?.online ? (node.services || []).filter(serviceHasProblem).length : 0, restarts = (node?.services || []).reduce((sum, service) => sum + (service.restarts || 0), 0);
  const note = [top ? `<span title="CPU 最高的服务：${esc(top.name)}">最高 CPU ${Number.isFinite(top.cpu_percent) ? top.cpu_percent.toFixed(1) + '%' : '采样中'} · 内存 ${fmtGB(top.mem_rss)}</span>` : '', restarts ? `<span title="受管服务异常退出后被自动拉起的次数合计">重启 ${restarts} 次</span>` : ''].filter(Boolean).join(' · ');
  const samples = top ? serviceMetricHistory.get(node.id + '\u0000' + top.name)?.points || [] : [];
  const chart = metricSpark(samples, 'cpu', 'var(--accent)') || '<span class="metric-mini-placeholder">积累趋势中…</span>';
  return `<div id="serviceTrendTile" class="sit sit-extra"><div class="sit-l">受管服务</div><div class="sit-v"><span class="cpu-summary"><button class="metric-count-link" type="button" onclick="openServiceMetrics()" title="查看受管服务 CPU / 内存趋势">${running.length} 个运行中</button>${problems ? `<button class="sit-problem" type="button" onclick="openProblem(${jsArg(node.id)})" title="在服务列表中只看异常的服务">${problems} 异常</button>` : ''}</span><span class="lbl service-tile-note">${note}</span><span class="metric-tile-footer">${chart}</span></div></div>`;
}

function openServiceMetrics() {
  const node = nodes.find(item => item.id === selId);
  if (!node) return;
  document.getElementById('serviceMetricsTitle').textContent = '受管服务 CPU / 内存趋势 · ' + (node.label || node.name);
  openDrawer('serviceMetricsDrawer');
  renderServiceMetrics(node);
}

function fmtCount(value) {
  const n = Math.max(0, Number(value) || 0);
  return n >= 10000 ? (n / 10000).toFixed(1) + ' 万' : n < 10 && n % 1 ? n.toFixed(1) : n.toFixed(0);
}

function tcpLine(info) {
  const tcp = info?.tcp;
  if (!tcp || !(tcp.established >= 0)) return '';
  const waiting = tcp.time_wait >= 0;
  return `<br><span class="lbl" title="整台机器已建立的 TCP 连接（含 CLOSE_WAIT）${waiting ? ' ' + tcp.established + '，TIME_WAIT ' + tcp.time_wait : ''}；持续增长可能是连接泄漏">连接 ${fmtCount(tcp.established)}${waiting ? ' · TW ' + fmtCount(tcp.time_wait) : ''}</span>`;
}

function machineIOTiles(info, nodeID) {
  const unavailable = !info ? '节点离线' : info.error ? '采集失败' : '不可用';
  const io = info?.disk_io, net = info?.network_io;
  const samples = machineMetricHistory.get(nodeID) || [];
  const pressure = io?.pressure_some >= 0 ? ` · <span title="最近 10 秒有任务在等待磁盘的时间占比">压力 ${io.pressure_some.toFixed(1)}%</span>` : '';
  const diskValue = !io ? `<b>${unavailable}</b>` : !io.device ? `<b>读写不可用</b><br><span class="lbl">I/O 压力 ${io.pressure_some.toFixed(1)}%</span>` : !io.sampled ? '<b>采样中…</b>' :
    `<span class="metric-main"><b style="color:var(--accent)">读 ${fmtSize(io.read_bps)}/s</b><br><b style="color:var(--warn)">写 ${fmtSize(io.write_bps)}/s</b><br><span class="lbl"><span title="平均每次读写耗时">延迟 ${io.operations_ps > 0 ? io.latency_ms.toFixed(1) + ' ms' : '—'}</span> · <span title="每秒读写次数（IOPS）">${fmtCount(io.operations_ps)} 次/秒</span>${pressure}</span></span><span class="metric-tile-footer">${metricPairSpark(samples, 'diskRead', 'diskWrite', 'var(--warn)', '磁盘读写')}</span>`;
  const netValue = !net ? `<b>${unavailable}</b>` : !net.sampled ? '<b>采样中…</b>' :
    `<span class="metric-main"><b style="color:var(--accent)">↓ ${fmtSize(net.receive_bps)}/s</b><br><b style="color:var(--ok)">↑ ${fmtSize(net.send_bps)}/s</b><br><span class="lbl" title="网卡累计计数">错误 ${net.receive_errors + net.send_errors}${net.drops_available ? ' · 丢弃 ' + (net.receive_drops + net.send_drops) : ''}</span>${tcpLine(info)}</span><span class="metric-tile-footer">${metricPairSpark(samples, 'netReceive', 'netSend', 'var(--ok)', '网络收发')}</span>`;
  return siTile('磁盘 I/O', diskValue, null, 'sit-extra') + siTile('网络', netValue, null, 'sit-extra');
}

// The whole disk tile opens the disk drawer; its title is the keyboard target.
document.addEventListener('click', event => {
  if (event.target.closest('#siData .sit-disk') && !event.target.closest('.sit-link')) openDisks();
});

// Only the words themselves, and only for the super administrator.
document.addEventListener('click', event => {
  const trigger = event.target.closest('#siData [data-res-tune]');
  if (trigger && myRole === 'admin') openResourceTune(trigger.dataset.resTune);
});

async function pollSysInfo(periodic = false) {
  const box = document.getElementById('siData');
  if (!box || !selId || !roleMenuAllowed('monitoring') || siBusyNode === selId) return;
  const n = nodes.find(x => x.id === selId);
  if (!n) return;
  if (!n.online) { box.removeAttribute('aria-busy'); box.innerHTML = '<span class="lbl">节点离线，无法采集机器信息</span>'; return; }
  const nodeId = selId, ticket = ++siRequest;
  siBusyNode = nodeId;
  try {
    const d = await api('GET', `/api/nodes/${encodeURIComponent(nodeId)}/sysinfo`);
    if (ticket !== siRequest || selId !== nodeId || box !== document.getElementById('siData')) return;
    rememberMachineMetrics(nodeId, d);
    if (periodic && selectingIn(box)) return; // selected while the reading was on its way
    box.removeAttribute('aria-busy');
    box.innerHTML =
      cpuTile(d) +
      siTile(typeof myRole !== 'undefined' && myRole === 'admin' ? '<span data-res-tune="memory">内存</span>' : '内存', memoryMiniView(d), null) +
      siTile(canManageDisks(n) ? '<button type="button" class="sit-link" data-role-action="machine.terminal" onclick="openDisks()" title="查看磁盘、挂载未使用的盘">物理磁盘 ›</button>' : '物理磁盘', fullestMountLine(d) + physicalDisksInline(d), null, canManageDisks(n) ? 'sit-click sit-disk' : '') +
      machineIOTiles(d, nodeId) + serviceMetricTile(n) +
      siTile('系统信息', systemInfoTile(d), null);
  } catch (e) {
    if (ticket === siRequest && selId === nodeId && box === document.getElementById('siData')) {
      box.removeAttribute('aria-busy');
      box.innerHTML = '<span class="lbl">机器信息采集失败: ' + esc(e.message) + '</span>';
    }
  } finally {
    if (ticket === siRequest) {
      siBusyNode = '';
    }
  }
}
