// node scripts/test-machine-resource-view.js
// Exercise the actual inline resource-rendering functions without a desktop browser.
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const assert = require('assert');

const html = require('./lib/ui-page').indexHtml();
const fn = name => {
  const match = html.match(new RegExp(`function ${name}\\([\\s\\S]*?\\n}\\n`));
  assert(match, `missing function ${name}`);
  return match[0];
};
const context = {meterColor:percent => percent >= 90 ? 'red' : percent >= 75 ? 'orange' : 'blue'};
vm.createContext(context);
vm.runInContext([fn('esc'),fn('fmtSize'),fn('fmtGB'),fn('fmtUpDays'),fn('fmtCount'),fn('siTile'),fn('cpuLoadLine'),fn('cpuCoreBars'),fn('cpuTile'),fn('memorySwapLine'),fn('memoryMiniView'),fn('mountUsageList'),fn('mountUsageText'),fn('fullestMountLine'),fn('physicalDisksInline'),fn('clockOffsetLine'),fn('systemInfoTile'),fn('tcpLine')].join('\n'), context);

assert.strictEqual(context.fmtSize(771.8859240659858), '771.9 B');
assert.strictEqual(context.fmtSize(0), '0 B');
assert.strictEqual(context.fmtSize(1382), '1.3 KB');

const info = {cpu_cores:[4,17,52,9],mem_total:16*1024**3,mem_used:8*1024**3,
  physical_disks:[{name:'disk0',size:1024**4,used:256*1024**3},{name:'disk1',size:512*1024**3,used:256*1024**3}]};
const cpu = context.cpuCoreBars(info);
assert.strictEqual((cpu.match(/<rect /g) || []).length, 4);
assert(cpu.includes('核心 2: 52.0%') && cpu.includes('class="cpu-core-chart"'));
const memory = context.memoryMiniView(info);
assert(memory.includes('class="memory-ring"') && memory.includes('--memory-used:50.0%'));
assert(memory.includes('已用：8.0 GB') && memory.includes('总计：16.0 GB'));
const disks = context.physicalDisksInline(info);
assert.strictEqual((disks.match(/class="physical-disk-row"/g) || []).length, 2);
assert(disks.includes('disk0') && disks.includes('256.0 GB / 1.0 TB') && disks.includes('width:25.0%') && disks.includes('width:50.0%'));
assert(context.physicalDisksInline({physical_disks:[{name:'unmapped',size:100*1024**3}]}).includes('已用不可用 / 100.0 GB'));
const system = context.systemInfoTile({os:'linux',os_name:'银河麒麟',os_version:'V10',kernel_version:'4.19.90',os_bits:64,uptime_sec:3*86400});
assert(system.includes('银河麒麟') && system.includes('版本 V10 · 64 位') && system.includes('内核 4.19.90') && system.includes('运行 3 天'));
assert(context.systemInfoTile({os:'windows',os_name:'Windows 11',os_version:'10.0.22631',os_bits:64,uptime_sec:3600}).includes('Windows 11'));
assert(!html.includes('id="machineResourceDrawer"') && !html.includes('openMachineResource('));

const GB = 1024 ** 3;
// ---- load: hidden on Windows and old Agents, colored by the queue per core ----
const load = (values, cores = 4) => context.cpuLoadLine({ load: values, num_cpu: cores });
assert(load([0.5, 1.25, 12.345]).includes('负载 0.50 · 1.25 · 12.3') && !/warn-text|err-text/.test(load([3.9, 1, 1])));
assert(load([4, 1, 1]).includes('warn-text') && load([8, 1, 1]).includes('err-text') && load([123.4, 1, 1]).includes('负载 123 ·'));
for (const missing of [undefined, null, [], [1, 2], ['<b>', 1, 2], 'x']) assert.strictEqual(load(missing), '');
const tile = context.cpuTile({ cpu_percent: 37.44, num_cpu: 4, cpu_cores: [1, 2], load: [1, 2, 3] });
assert(tile.includes('37.4%') && tile.includes('4 核') && tile.includes('负载') && tile.includes('cpu-core-chart'));
// ---- memory: available always, swap or Windows commit when reported ----
assert(memory.includes('可用 8.0 GB') && !memory.includes('交换') && !memory.includes('提交'));
const swap = (used, total) => context.memorySwapLine({ swap_used: used * GB, swap_total: total * GB });
assert(swap(1, 8).includes('交换：1.0 GB') && swap(1, 8).includes('1.0 GB / 8.0 GB') && !/warn-text|err-text/.test(swap(1, 8)));
assert(swap(4, 8).includes('warn-text') && swap(6.4, 8).includes('err-text') && swap(0, 8).includes('交换：0<') && swap(0, 0) === '');
const commit = context.memorySwapLine({ commit_used: 18 * GB, commit_total: 20 * GB });
assert(commit.includes('提交：18.0 GB') && commit.includes('err-text') && !context.memorySwapLine({ commit_used: 10 * GB, commit_total: 20 * GB }).includes('warn-text'));
// ---- fullest mount point ----
const mount = (path, used, available, inode) => ({ path, used: used * GB, available: available * GB, total: (used + available) * GB, inode_percent: inode });
const fullest = list => context.fullestMountLine({ mounts: list });
assert(fullest([mount('/', 45, 55), mount('/data', 92, 8)]).includes('最满 /data</span><b>92%'));
assert(fullest([mount('/', 45, 55), mount('/data', 92, 8)]).includes('err-text') && fullest([mount('/', 75, 25)]).includes('warn-text') && !/warn-text|err-text/.test(fullest([mount('/', 74, 26)])));
assert(fullest([mount('/', 80, 20), mount('/logs', 10, 90, 97.4)]).includes('最满 /logs</span><b>文件数 98%'));
assert(fullest([mount('/', 13.1, 86.9)]).includes('<b>14%') && fullest([mount('/', 89.2, 10.8)]).includes('err-text'));
assert(fullest([mount('/reserved', 95, 0)]).includes('100%'));
assert(fullest([mount('/<img src=x onerror=1>', 1, 1)]).includes('&lt;img') && !fullest([mount('/<img src=x onerror=1>', 1, 1)]).includes('<img'));
assert(fullest([mount('/a', 1, 9), mount('/b', 2, 8)]).match(/title="[^"]*\/b {2}20%[^"]*\/a {2}10%/s));
for (const missing of [undefined, null, [], [{ path: '/x' }], [{ used: 1, available: 1 }]]) assert.strictEqual(context.fullestMountLine({ mounts: missing }), '');
// ---- TCP connections ----
assert(context.tcpLine({ tcp: { established: 128, time_wait: 35 } }).includes('连接 128 · TW 35') && context.tcpLine({ tcp: { established: 12894, time_wait: 3521 } }).includes('连接 1.3 万 · TW 3521'));
assert(context.fmtCount(0) === '0' && context.fmtCount(3.25) === '3.3' && context.fmtCount(1342.6) === '1343' && context.fmtCount(undefined) === '0');
assert(context.tcpLine({ tcp: { established: 7, time_wait: -1 } }).includes('连接 7<') && !context.tcpLine({ tcp: { established: 7, time_wait: -1 } }).includes('TW'));
for (const missing of [undefined, null, {}, { tcp: null }, { tcp: { established: -1 } }]) assert.strictEqual(context.tcpLine(missing), '');
// ---- clock ----
const clock = ms => context.clockOffsetLine({ clock_offset_ms: ms });
assert(clock(0).includes('时间与控制端一致') && clock(-1999).includes('一致') && clock(undefined) === '' && clock(null) === '');
assert(clock(3000).includes('比控制端快 3 秒') && !/warn-text|err-text/.test(clock(3000)) && clock(-5000).includes('比控制端慢 5 秒') && clock(-5000).includes('warn-text'));
assert(clock(192000).includes('快 3 分 12 秒') && clock(192000).includes('err-text') && clock(-28800000).includes('慢 8.0 小时') && clock(86400000 * 2).includes('快 2.0 天'));
assert(!system.includes('控制端'));
console.log('PASS: load, available memory and swap, fullest mount, TCP connections, clock offset; inline per-core CPU bars, memory ring, whole-disk bars, and compact OS identity');
