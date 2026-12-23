// ---- 全部机器基本信息（主页“机器连接”卡片点开的抽屉）----
// The table is drawn at once from the machine list the page already has; the
// live readings, which need the monitoring menu, fill in when they arrive.
let machinesReadings = {}, machinesSampledAt = '', machinesReading = false, machinesReadError = '', machinesTicket = 0, machinesRefreshing = false;
let machinesState = 'all', machinesSort = { key: '', dir: 1 };
const machinesLoadLimit = 85;

const machinesStates = [
  ['all', '全部', () => true],
  ['online', '在线', row => row.node.online],
  ['offline', '离线', row => !row.node.online],
  ['mismatch', '版本不一致', row => row.mismatched],
  ['problem', '高负载/异常', row => !row.node.online || row.problems > 0 || row.timedOut || [row.cpu, row.mem, row.disk?.percent].some(value => value >= machinesLoadLimit)]
];

// Sort values are compared in order; null sorts last in either direction.
const machinesColumns = [
  { key: 'name', label: '机器', sort: row => [row.name] },
  { key: 'state', label: '状态', sort: row => [row.node.online ? row.node.agent_upgrading ? 1 : 0 : 2, row.latencySort] },
  { key: 'ip', label: 'IP' },
  { key: 'os', label: '操作系统' },
  { key: 'cpu', label: 'CPU', live: true, sort: row => [row.cpu, row.info?.num_cpu || null], title: 'CPU 使用率；相同时按核数' },
  { key: 'mem', label: '内存', live: true, sort: row => [row.mem, row.info?.mem_total || null], title: '内存使用率；相同时按总量' },
  { key: 'disk', label: '磁盘', live: true, sort: row => [row.disk ? row.disk.percent : null, row.disk?.room || null], title: '占用最高的挂载点，与控制端信息里的“最满”口径一致' },
  { key: 'uptime', label: '开机时长', live: true, sort: row => [row.info?.uptime_sec >= 0 ? row.info.uptime_sec : null] },
  { key: 'latency', label: '延迟', sort: row => [row.latencySort] },
  { key: 'version', label: 'Agent 版本', sort: row => [row.node.version || null] },
  { key: 'services', label: '服务', sort: row => [row.services.length, row.running], title: '运行中的服务 / 服务总数；按总数排序' }
];

function machinesDrawerOpen() { return !!document.getElementById('machinesDrawer')?.classList.contains('open'); }
function machinesVisibleColumns() { return machinesColumns.filter(column => !column.live || roleMenuAllowed('monitoring')); }

function openMachinesDrawer() {
  openDrawer('machinesDrawer');
  loadMachinesReadings(); // first, so that the list says it is reading
  renderMachines();
}

async function loadMachinesReadings() {
  if (!roleMenuAllowed('monitoring')) return;
  const ticket = ++machinesTicket;
  machinesReading = true;
  renderMachines(true);
  try {
    const data = await api('GET', '/api/machines/sysinfo');
    if (ticket !== machinesTicket) return;
    machinesReadings = data?.machines || {};
    machinesSampledAt = data?.sampled_at || '';
    machinesReadError = '';
  } catch (e) {
    if (ticket !== machinesTicket) return;
    machinesReadError = e.message;
  }
  machinesReading = false;
  renderMachines(true);
}

async function refreshMachinesOverview() {
  if (machinesRefreshing) return;
  const button = document.getElementById('machinesRefreshBtn');
  machinesRefreshing = true;
  button.disabled = true; button.textContent = '刷新中…';
  try {
    const [listed] = await Promise.all([refresh(true), loadMachinesReadings()]);
    if (!listed) toast('刷新机器列表失败，请稍后重试', true);
  } finally {
    machinesRefreshing = false;
    button.disabled = false; button.textContent = '刷新';
    renderMachines();
  }
}

// ---- 每台机器一行的数据，表格、筛选、排序和导出共用 ----
function machineGroupKey(node) {
  if (node.child) return 'child:' + node.child.id;
  return 'group:' + (nodeGroups.some(group => group.id === node.group_id) ? node.group_id : '');
}
function machineChildGroup(node) { return [node.child.path.slice(1).join(' / '), node.child.group].filter(Boolean).join(' · '); }
function machineGroupText(node) {
  return node.child ? '下级 · ' + [node.child.name, machineChildGroup(node)].filter(Boolean).join(' · ') : nodeGroupLabel(node.group_id) || '未分组';
}

function machineFullestDisk(info) {
  const mounts = mountUsageList(info);
  if (mounts.length) return { ...mounts[0], mounts };
  if (!(info.disk_total > 0)) return null;
  const used = info.disk_used || 0, percent = Math.ceil(used / info.disk_total * 100);
  return { path: info.disk_path || '', used, room: info.disk_total, percent, byInode: false, mounts: [] };
}

function machineRow(node) {
  const reading = node.online && roleMenuAllowed('monitoring') ? machinesReadings[node.id] || null : null;
  const info = reading && !reading.error ? reading : null, services = node.services || [];
  const timedOut = !!(node.online && node.latency_probe && node.latency_error);
  const latency = node.online && node.latency_probe && !timedOut && Number.isFinite(node.latency_ms) ? node.latency_ms : null;
  const expected = nodeExpectedVersion(node);
  return {
    node, info, services, timedOut, latency, expected, error: reading?.error || '',
    name: node.label || node.name || node.id, group: machineGroupText(node),
    hostname: info?.hostname || node.name || '',
    cpu: info && info.cpu_percent >= 0 ? info.cpu_percent : null,
    mem: info && info.mem_total > 0 ? Math.min(100, (info.mem_used || 0) / info.mem_total * 100) : null,
    disk: info ? machineFullestDisk(info) : null,
    latencySort: timedOut ? Infinity : latency,
    running: services.filter(service => service.state === 'running').length,
    problems: node.online ? services.filter(serviceHasProblem).length : 0,
    mismatched: !!(node.online && expected && node.version !== expected)
  };
}

function machineSearchText(row) {
  const { node, info } = row;
  return [row.name, node.name, node.id, node.ip, row.hostname, row.group, info?.os_name, info?.os_version, info?.kernel_version, node.os, node.arch, node.version, node.data_dir].filter(Boolean).join('\n').toLowerCase();
}

function machineCompare(a, b) {
  if (a == null || b == null) return 0;
  return typeof a === 'string' ? a.localeCompare(b, 'zh-CN', { numeric: true }) : a === b ? 0 : a < b ? -1 : 1;
}

// The default order is the one of the machine list on the left: root, the
// groups in their order, then the child controllers.
function machinesOrdered(rows) {
  const column = machinesVisibleColumns().find(item => item.key === machinesSort.key);
  const groups = nodeGroups.map(group => 'group:' + group.id), children = childNodeSections().map(section => 'child:' + section.id);
  const place = new Map(['group:', ...groups, ...children].map((key, index) => [key, index]));
  const keyed = rows.map((row, index) => ({ row, index, place: place.get(machineGroupKey(row.node)) || 0, values: column ? column.sort(row) : [] }));
  return keyed.sort((a, b) => {
    for (let i = 0; i < a.values.length; i++) {
      if ((a.values[i] == null) !== (b.values[i] == null)) return a.values[i] == null ? 1 : -1;
      const order = machineCompare(a.values[i], b.values[i]);
      if (order) return order * machinesSort.dir;
    }
    return a.place - b.place || a.index - b.index;
  }).map(item => item.row);
}

// What the drawer shows now: the search and the group apply to the counts of
// the state buttons too.
function machinesShown() {
  const query = document.getElementById('machinesSearch').value.trim().toLowerCase(), group = document.getElementById('machinesGroup').value;
  const scoped = nodes.map(machineRow).filter(row =>
    (group === 'all' || machineGroupKey(row.node) === group || row.node.child && machineGroupKey(row.node) + '|' + machineChildGroup(row.node) === group) &&
    (!query || machineSearchText(row).includes(query)));
  const match = machinesStates.find(([key]) => key === machinesState)[2];
  return { scoped, rows: machinesOrdered(scoped.filter(match)) };
}

// ---- 工具栏 ----
function setMachinesState(key) { machinesState = key; renderMachines(); }

function sortMachines(key) {
  if (machinesSort.key !== key) machinesSort = { key, dir: 1 };
  else machinesSort = machinesSort.dir === 1 ? { key, dir: -1 } : { key: '', dir: 1 };
  renderMachines();
}

function sortMachinesKey(event, key) {
  if (event.key !== 'Enter' && event.key !== ' ') return;
  event.preventDefault();
  sortMachines(key);
}

function renderMachinesGroups() {
  const select = document.getElementById('machinesGroup'), options = [['all', '全部分组'], ['group:', '未分组（根目录）'], ...nodeGroups.map(group => ['group:' + group.id, group.name])];
  for (const section of childNodeSections()) {
    options.push(['child:' + section.id, '下级 · ' + section.name]);
    for (const name of new Set(section.members.map(machineChildGroup).filter(Boolean))) options.push(['child:' + section.id + '|' + name, '下级 · ' + section.name + ' · ' + name]);
  }
  const signature = JSON.stringify(options), value = select.value;
  if (select.dataset.options === signature) return;
  select.dataset.options = signature;
  select.innerHTML = options.map(([key, label]) => `<option value="${esc(key)}">${esc(label)}</option>`).join('');
  select.value = options.some(([key]) => key === value) ? value : 'all';
}

function renderMachinesStates(scoped) {
  const box = document.getElementById('machinesStates');
  if (!box.children.length) box.innerHTML = machinesStates.map(([key]) => `<button type="button" data-state="${key}" onclick="setMachinesState('${key}')"></button>`).join('');
  machinesStates.forEach(([key, label, match], index) => {
    const button = box.children[index], count = scoped.filter(match).length, text = label + ' ' + count;
    if (button.textContent !== text) button.textContent = text;
    button.setAttribute('aria-pressed', String(key === machinesState));
    button.classList.toggle('seg-bad', count > 0 && (key === 'offline' || key === 'problem'));
  });
}

function renderMachinesNote() {
  const note = document.getElementById('machinesNote');
  const html = !roleMenuAllowed('monitoring') ? '' : machinesReading ? '硬件信息采集中…'
    : machinesReadError ? `<span class="err-text">硬件信息读取失败：${esc(machinesReadError)}</span>` : machinesSampledAt ? '硬件信息采集于 ' + esc(machinesSampledAt) : '';
  if (note.innerHTML !== html) note.innerHTML = html;
}

// ---- 表格 ----
function machineLevel(percent) { return percent >= 90 ? 'err-text' : percent >= 75 ? 'warn-text' : ''; }
function machineSize(bytes) { return bytes > 0 ? fmtGB(bytes) : '0'; }
function machineCell(main, sub = '', title = '') {
  return `<td${title ? ` title="${esc(title)}"` : ''}>${main}${sub ? `<div class="machine-sub">${sub}</div>` : ''}</td>`;
}

// An online machine without a reading: still being read, failed, or not read.
function machineNoReading(row, first) {
  if (!row.node.online) return '<td class="machine-none">-</td>';
  if (row.error) return first ? `<td title="${esc(row.error)}"><span class="err-text">采集失败</span><div class="machine-sub">${esc(row.error)}</div></td>` : '<td class="machine-none">-</td>';
  return `<td class="machine-none">${machinesReading ? '采集中…' : '-'}</td>`;
}

function machineOSText(row) {
  const info = row.info, platform = row.node.os + '/' + row.node.arch;
  if (!info?.os_name) return { main: platform, title: platform };
  const name = [info.os_name, info.os_version].filter(Boolean).join(' ');
  return { name, bits: info.os_bits ? '· ' + info.os_bits + '位' : '', main: name + (info.os_bits ? ' · ' + info.os_bits + '位' : ''), title: [name, platform, info.kernel_version && '内核 ' + info.kernel_version].filter(Boolean).join('\n') };
}

function machineDiskTitle(row) {
  const mounts = row.disk.mounts.map(mountUsageText);
  return [mounts.length ? '各挂载点占用，最满的在前' : '', ...mounts, row.node.data_dir ? 'Agent 数据目录 ' + row.node.data_dir : ''].filter(Boolean).join('\n');
}

const machineCells = {
  name(row) {
    const { node } = row, host = row.hostname && row.hostname !== row.name ? row.hostname : '';
    return machineCell(`<button type="button" class="sit-link" data-role-action="" data-focus="${esc('name ' + node.id)}" onclick="openMachineFromList(${jsArg(node.id)})">${esc(row.name)}</button>`,
      esc([row.group, host].filter(Boolean).join(' · ')), [row.name, host && '主机名 ' + host, node.data_dir && '数据目录 ' + node.data_dir, '节点 ID ' + node.id].filter(Boolean).join('\n'));
  },
  state({ node }) {
    if (!node.online) {
      const seen = node.last_seen && !String(node.last_seen).startsWith('0001-') ? fmtDateTime(node.last_seen) : '';
      return machineCell('<span class="tag failed">离线</span>', esc(seen), seen ? '上次在线 ' + seen : '');
    }
    return machineCell(node.agent_upgrading ? '<span class="tag starting">升级中</span>' : '<span class="tag ok">在线</span>');
  },
  ip({ node }) { return machineCell(esc(node.ip || '-')); },
  os(row) { const text = machineOSText(row); return `<td class="machine-os" title="${esc(text.title)}">${text.bits ? `${esc(text.name)} <span class="machine-bits">${esc(text.bits)}</span>` : esc(text.main)}</td>`; },
  cpu(row) {
    if (!row.info) return machineNoReading(row, true);
    const load = Array.isArray(row.info.load) && row.info.load.length === 3 && row.info.load.every(Number.isFinite) ? row.info.load.map(value => value.toFixed(2)).join(' / ') : '';
    const main = row.cpu === null ? '-' : `<b class="${machineLevel(row.cpu)}">${row.cpu.toFixed(1)}%</b>`;
    return machineCell(main + (row.info.num_cpu ? ` <span class="machine-sub">${row.info.num_cpu} 核</span>` : ''), load ? '负载 ' + load : '', load ? '最近 1 / 5 / 15 分钟的平均负载' : '');
  },
  mem(row) {
    if (!row.info) return machineNoReading(row);
    if (row.mem === null) return machineCell('-');
    return machineCell(`<b class="${machineLevel(row.mem)}">${row.mem.toFixed(1)}%</b>`, `${machineSize(row.info.mem_used)} / ${machineSize(row.info.mem_total)}`);
  },
  disk(row) {
    if (!row.info) return machineNoReading(row);
    if (!row.disk) return machineCell('-');
    const disk = row.disk;
    return machineCell(`<span class="machine-disk"><b class="${machineLevel(disk.percent)}">${disk.byInode ? '文件数 ' : ''}${disk.percent}%</b> <span class="machine-path">${esc(disk.path)}</span></span>`, `${machineSize(disk.used)} / ${machineSize(disk.room)}`, machineDiskTitle(row));
  },
  uptime(row) {
    if (!row.info) return machineNoReading(row);
    return machineCell(esc(fmtUpDays(row.info.uptime_sec)), Math.abs(row.info.clock_offset_ms) >= 10000 ? clockOffsetLine(row.info) : '');
  },
  latency(row) { return machineCell(row.timedOut ? '<span class="err-text">超时</span>' : row.latency === null ? '-' : row.latency + ' ms'); },
  version(row) {
    const version = esc(row.node.version || '-');
    return row.mismatched ? machineCell(`<span class="warn-text">${version}</span>`, '', '与控制端版本不一致，预期 ' + row.expected) : machineCell(version);
  },
  services(row) {
    return machineCell(`${row.running} / ${row.services.length}`, row.problems ? `<button type="button" class="sit-problem" data-role-action="" data-focus="${esc('problem ' + row.node.id)}" onclick="openMachineProblems(${jsArg(row.node.id)})" title="打开这台机器，只看异常的服务">${row.problems} 异常</button>` : '');
  }
};

function machinesTableHtml(rows) {
  const columns = machinesVisibleColumns();
  const head = columns.map(column => {
    if (!column.sort) return `<th>${column.label}</th>`;
    const sorted = machinesSort.key === column.key;
    return `<th class="sortable" tabindex="0" data-sort="${column.key}" data-focus="sort ${column.key}" aria-sort="${sorted ? machinesSort.dir > 0 ? 'ascending' : 'descending' : 'none'}" title="${esc((column.title ? column.title + '。' : '') + '点击切换升序、降序、默认顺序')}" onclick="sortMachines('${column.key}')" onkeydown="sortMachinesKey(event,'${column.key}')">${column.label}<span class="machine-sort">${sorted ? machinesSort.dir > 0 ? '▲' : '▼' : ''}</span></th>`;
  }).join('');
  const body = rows.map(row => `<tr data-node-id="${esc(row.node.id)}">${columns.map(column => machineCells[column.key](row)).join('')}</tr>`).join('');
  return `<table class="machines-table"><thead><tr>${head}</tr></thead><tbody>${body}</tbody></table>`;
}

// passive: drawn because data arrived, not because the user acted, so text
// being selected in the list is left alone until the next time.
function renderMachines(passive = false) {
  if (!machinesDrawerOpen()) return;
  const wrap = document.getElementById('machinesWrap');
  renderMachinesGroups();
  renderMachinesNote();
  const { scoped, rows } = machinesShown();
  renderMachinesStates(scoped);
  document.getElementById('machinesDrawerCount').textContent = rows.length === nodes.length ? `共 ${nodes.length} 台` : `显示 ${rows.length} / ${nodes.length} 台`;
  if (passive && selectingIn(wrap)) return;
  const html = rows.length ? machinesTableHtml(rows) : `<div class="empty">${!nodesAppliedRead ? '正在读取机器…' : nodes.length ? '没有符合条件的机器' : '没有可查看的机器'}</div>`;
  if (wrap.renderedHtml === html) return;
  const focused = wrap.contains(document.activeElement) ? document.activeElement.dataset.focus : '', top = wrap.scrollTop, left = wrap.scrollLeft;
  wrap.renderedHtml = html;
  wrap.innerHTML = html;
  wrap.scrollTop = top; wrap.scrollLeft = left;
  if (focused) [...wrap.querySelectorAll('[data-focus]')].find(element => element.dataset.focus === focused)?.focus({ preventScroll: true });
}

function openMachineFromList(id) { closeDrawers(); selNode(id); }
function openMachineProblems(id) { closeDrawers(); openProblem(id); }

// ---- 导出 CSV ----
// A cell a spreadsheet would run as a formula is kept as text with a leading
// quote; plain numbers and the "-" placeholder stay as they are.
function machinesCSVCell(value) {
  let text = value == null ? '' : String(value);
  if (/^\s*[=+@-]|^[\t\r\n]/.test(text) && text !== '-' && !/^-?\d+(\.\d+)?$/.test(text)) text = "'" + text;
  return '"' + text.replace(/"/g, '""') + '"';
}

function machinesCSV(rows) {
  const round = value => value === null ? '' : value.toFixed(1), size = bytes => bytes > 0 ? fmtGB(bytes) : '';
  const columns = [
    ['机器', row => row.name], ['主机名', row => row.hostname], ['分组', row => row.group], ['节点 ID', row => row.node.id],
    ['状态', row => !row.node.online ? '离线' : row.node.agent_upgrading ? '升级中' : '在线'], ['最后在线', row => row.node.last_seen && !String(row.node.last_seen).startsWith('0001-') ? fmtDateTime(row.node.last_seen) : ''],
    ['IP', row => row.node.ip || '-'], ['操作系统', row => machineOSText(row).main], ['平台', row => row.node.os + '/' + row.node.arch]
  ];
  if (roleMenuAllowed('monitoring')) columns.push(
    ['内核', row => row.info?.kernel_version], ['CPU 使用率(%)', row => round(row.cpu)], ['CPU 核数', row => row.info?.num_cpu], ['负载(1/5/15 分钟)', row => (row.info?.load || []).join(' / ')],
    ['内存使用率(%)', row => round(row.mem)], ['内存已用', row => size(row.info?.mem_used)], ['内存总计', row => size(row.info?.mem_total)],
    ['磁盘最高占用(%)', row => row.disk?.percent], ['最满分区', row => row.disk?.path], ['分区已用', row => size(row.disk?.used)], ['分区总量', row => size(row.disk?.room)],
    ['各挂载点占用', row => (row.disk?.mounts || []).map(mountUsageText).join('；')], ['开机时长', row => row.info ? fmtUpDays(row.info.uptime_sec) : ''], ['时钟偏差(毫秒)', row => row.info?.clock_offset_ms], ['采集失败原因', row => row.error]);
  columns.push(['延迟(ms)', row => row.timedOut ? '超时' : row.latency], ['Agent 版本', row => row.node.version || '-'], ['版本不一致', row => row.mismatched ? '是，预期 ' + row.expected : ''],
    ['运行中服务', row => row.running], ['服务总数', row => row.services.length], ['异常服务', row => row.problems], ['数据目录', row => row.node.data_dir]);
  return [columns.map(([label]) => label), ...rows.map(row => columns.map(([, value]) => value(row)))].map(line => line.map(machinesCSVCell).join(',')).join('\r\n');
}

function exportMachinesCSV() {
  const { rows } = machinesShown();
  if (!rows.length) { toast('没有可导出的机器', true); return; }
  const now = new Date(), two = value => String(value).padStart(2, '0');
  const stamp = `${now.getFullYear()}${two(now.getMonth() + 1)}${two(now.getDate())}-${two(now.getHours())}${two(now.getMinutes())}${two(now.getSeconds())}`;
  const url = URL.createObjectURL(new Blob(['﻿' + machinesCSV(rows)], { type: 'text/csv;charset=utf-8' }));
  const link = document.createElement('a');
  link.href = url; link.download = `jarpilot-machines-${stamp}.csv`;
  document.body.appendChild(link); link.click(); link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
  toast(`已导出 ${rows.length} 台机器`);
}
