// node scripts/test-machine-resource-view.js
// Exercise the actual inline resource-rendering functions without a desktop browser.
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const assert = require('assert');

const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
const fn = name => {
  const match = html.match(new RegExp(`function ${name}\\([\\s\\S]*?\\n}\\n`));
  assert(match, `missing function ${name}`);
  return match[0];
};
const context = {meterColor:percent => percent >= 90 ? 'red' : percent >= 75 ? 'orange' : 'blue'};
vm.createContext(context);
vm.runInContext([fn('esc'),fn('fmtSize'),fn('fmtGB'),fn('fmtUpDays'),fn('cpuCoreBars'),fn('memoryMiniView'),fn('physicalDisksInline'),fn('systemInfoTile')].join('\n'), context);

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
console.log('PASS: inline per-core CPU bars, memory ring, whole-disk bars, and compact OS identity');
