// Run with node scripts/test-service-layout-ui.js; BROWSER_BIN may select Chrome/Chromium.
// JARPILOT_UI_ARTIFACTS optionally exports desktop.html/mobile.html/table.html previews for visual inspection.
// Exercises the real page in resizable same-origin frames with a mock API, without npm packages.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
window.layoutAPI = { calls: [], nodeReads: 0, nodes: parent.layoutFixture };
const response = data => ({ ok: true, status: 200, text: async () => JSON.stringify(data) });
window.fetch = async (url, options = {}) => {
  layoutAPI.calls.push({ url, method: options.method || 'GET' });
  if (url === '/api/me') return response({ role: 'admin' });
  if (url === '/api/nodes') { layoutAPI.nodeReads++; return response(layoutAPI.nodes); }
  if (url === '/api/server/info') return response({ version: '0.21.0', sysinfo: {cpu_percent:12,num_cpu:4,cpu_cores:[4,17,52,9],mem_total:16*1024**3,mem_used:8*1024**3,physical_disks:[{name:'disk0',size:1024**4},{name:'disk1',size:512*1024**3}]}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.endsWith('/nginx')) return response({ configured: false });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: layoutAPI.withDB ? [{ name: 'production-mysql-'.repeat(12), type: 'mysql', host: 'long-host-name-'.repeat(12), port: 3306, db_name: 'business-schema-'.repeat(8) }] : [] });
  if (url.endsWith('/ping')) return response({ ok: true, latency_ms: 12, version: 'mysql-server-version-'.repeat(10) });
  if (url.endsWith('/query')) return response({ columns: ['long-column-name-'.repeat(12), 'second-column', 'third-column'], rows: [['long-query-value-'.repeat(40), 'second value', 'third value']] });
  if (url.startsWith('/api/audit?')) return response({ entries: [{ time: '2026-10-10T14:24:40+08:00', role: 'admin', ip: '2001:db8:0000:0000:0000:0000:0000:1234', method: 'POST', path: '/api/nodes/n1/services/' + 'long-service-name-'.repeat(30) + '/restart', status: 200 }] });
  if (url.endsWith('/sysinfo')) return response({ hostname: 'server-with-a-long-hostname', cpu_percent: 12, cpu_cores:[4,17,52,9], mem_total: 17179869184, mem_used: 8589934592, disk_total: 43980465111040, disk_used: 21818433863, physical_disks:[{name:'disk0',size:1099511627776},{name:'disk1',size:549755813888}], disk_io:{sampled:true,read_bps:2048,write_bps:4096,latency_ms:1.5,operations_ps:10,device:'disk0',pressure_some:2.4}, network_io:{sampled:true,receive_bps:1024,send_bps:2048,receive_errors:1,send_errors:2,receive_drops:3,send_drops:4,drops_available:true} });
  if (/\\/logs\\?/.test(url)) return response({ lines: ['2026/10/10 INFO ready', 'long-log-message-'.repeat(30)] });
  throw new Error('Unexpected API: ' + url);
};
window.confirm = () => true;
if (parent.layoutStage === 0) { localStorage.clear(); sessionStorage.clear(); }
if (parent.layoutStage === 2) {
  Storage.prototype.getItem = Storage.prototype.setItem = Storage.prototype.removeItem = function () { throw new Error('Storage unavailable'); };
}
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, text) => { if (!ok) throw new Error(text); };
  // Chrome's virtual clock does not advance CSS transitions consistently; inspect their final layout.
  const motion = document.createElement('style'); motion.textContent = '* { transition: none !important; animation: none !important; }'; document.head.appendChild(motion);
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const el = id => document.getElementById(id);
  const rows = () => [...document.querySelectorAll('#svcTbody tr[data-service]')];
  const order = () => rows().map(row => row.dataset.service);
  const row = name => rows().find(item => item.dataset.service === name);
  const handle = name => row(name).querySelector('.svc-drag-handle');
  const expectedOrder = (expected, text) => assert(JSON.stringify(order()) === JSON.stringify(expected), text + ': ' + JSON.stringify(order()));
  const input = (id, value) => { el(id).value = value; el(id).dispatchEvent(new Event('input', { bubbles: true })); };
  const clickNode = async id => {
    const item = [...document.querySelectorAll('#nodeList .node')].find(n => (n.getAttribute('onclick') || '').includes("'" + id + "'"));
    assert(item, 'node button missing: ' + id); item.click(); await sleep(0);
  };
  const keyMove = async (name, key) => { const h = handle(name); h.focus(); h.dispatchEvent(new KeyboardEvent('keydown', { key, altKey: true, bubbles: true, cancelable: true })); await sleep(0); };
  const startDrag = name => {
    const h = handle(name), transfer = new DataTransfer();
    const event = new DragEvent('dragstart', { bubbles: true, cancelable: true, dataTransfer: transfer });
    h.dispatchEvent(event); return { source: h, transfer, event };
  };
  const drop = async (drag, targetName, after) => {
    const target = row(targetName), bounds = target.getBoundingClientRect();
    const init = { bubbles: true, cancelable: true, dataTransfer: drag.transfer, clientX: bounds.left + 15, clientY: bounds.top + bounds.height * (after ? .8 : .2) };
    target.dispatchEvent(new DragEvent('dragover', init));
    target.dispatchEvent(new DragEvent('drop', init));
    drag.source.dispatchEvent(new DragEvent('dragend', { bubbles: true, dataTransfer: drag.transfer }));
    await sleep(0);
  };
  const withinViewport = (item, text) => {
    const r = item.getBoundingClientRect();
    assert(r.width > 0 && r.height > 0 && r.left >= -1 && r.right <= innerWidth + 1 && r.top >= -1 && r.bottom <= innerHeight + 1, text + ' at ' + innerWidth + ': ' + JSON.stringify({ left:r.left, right:r.right, top:r.top, bottom:r.bottom }));
  };
  const noOverflow = text => {
    assert(document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1, text + ': page horizontally overflows at ' + innerWidth);
    assert(el('main').scrollWidth <= el('main').clientWidth + 1, text + ': main horizontally overflows at ' + innerWidth + ' (' + el('main').scrollWidth + '/' + el('main').clientWidth + ')');
    withinViewport(el('pageRefreshSel'), 'header refresh selector is clipped');
    withinViewport(document.querySelector('header button[onclick="refresh()"]'), 'header refresh button is clipped');
  };
  const resize = async width => {
    parent.resizeLayoutFrame(width, 900); await sleep(80);
    assert(innerWidth === width, 'test viewport did not resize to ' + width);
    // Virtual-time iframe resizing updates layout before Chrome flushes native resize events.
    window.dispatchEvent(new Event('resize')); await sleep(0);
  };
  const drawerUsable = () => {
    const drawer = el('logDrawer'); withinViewport(drawer, 'drawer exceeds viewport');
    [...drawer.querySelectorAll('.d-head button,.d-head select,.d-head input')].filter(item => getComputedStyle(item).display !== 'none').forEach(item => withinViewport(item, 'drawer control is clipped: ' + (item.textContent || item.id)));
    const body = el('logBody').getBoundingClientRect(); assert(body.height > 40 && body.bottom <= innerHeight + 1, 'drawer log area is unreachable');
  };
  const serviceTab = mode => {
    const action = { add: 'toggleAdd(true)', existing: 'toggleExistingService(true)', tomcat: 'toggleTomcat(true)' }[mode];
    const button = [...el('serviceDrawerTabs').querySelectorAll('button')].find(item => item.getAttribute('onclick') === action);
    assert(button, 'service drawer tab missing: ' + mode); button.click();
  };
  const column = key => [...el('serviceTable').querySelectorAll('thead th[data-col]')].find(th => th.dataset.col === key);
  const columnWidth = key => column(key).getBoundingClientRect().width;
  const columnGrip = key => column(key).querySelector('.svc-col-resizer');
  const beginColumnResize = (key, change) => {
    const grip = columnGrip(key), rect = grip.getBoundingClientRect(), x = rect.left + rect.width / 2;
    grip.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true, clientX: x, button: 0 }));
    document.dispatchEvent(new MouseEvent('mousemove', { bubbles: true, clientX: x + change, buttons: 1 }));
    return grip;
  };
  const finishColumnResize = async () => { document.dispatchEvent(new MouseEvent('mouseup', { bubbles: true })); await sleep(0); };
  const sameWidth = (key, width, text) => assert(Math.abs(columnWidth(key) - width) <= 2, text + ': ' + columnWidth(key) + ' != ' + width + ' col=' + document.querySelector('#serviceTable col[data-col="' + key + '"]')?.style.width + '/' + document.querySelector('#serviceTable col[data-col="' + key + '"]')?.getBoundingClientRect().width + ' table=' + el('serviceTable').style.width + '/' + el('serviceTable').getBoundingClientRect().width + ' saved=' + JSON.stringify(serviceColumnWidths));
  const stopTimers = () => { applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer); stopLogTimer(); };
  const scrollBox = () => document.querySelector('.service-table-scroll');
  const tableWidth = () => el('serviceTable').getBoundingClientRect().width;
  const serviceCol = key => document.querySelector('#serviceTable col[data-col="' + key + '"]');
  const fillsScroll = text => assert(scrollBox().clientWidth > 0 && Math.abs(tableWidth() - scrollBox().clientWidth) <= 2, text + ': table=' + tableWidth() + ' (style ' + el('serviceTable').style.width + ') card=' + scrollBox().clientWidth);
  // Default widths give the spare room to the name and file columns in equal parts.
  const flexColumnsExpanded = (text, base = 1250) => {
    const extra = scrollBox().clientWidth - base;
    assert(extra > 100, text + ': no spare width to share (' + scrollBox().clientWidth + ')');
    sameWidth('name', 138 + extra / 2, text + ' (name)'); sameWidth('jar', 108 + extra / 2, text + ' (file)');
    sameWidth('updated_at', 152, text + ' (the last-update column is not a flexible column)');
  };
  // One finished frame: layout and its ResizeObserver callbacks have run, with no window resize and no refresh.
  // Frames follow real time while timers follow Chrome's virtual clock, which races ahead whenever the page
  // idles. Untimed message tasks keep the page busy until the frame is done, so no refresh timer fires meanwhile.
  const frame = async () => {
    const reads = layoutAPI.nodeReads;
    await new Promise(resolve => {
      const channel = new MessageChannel(); let painted = false;
      channel.port1.onmessage = () => { if (painted) { channel.port1.close(); resolve(); } else channel.port2.postMessage(0); };
      requestAnimationFrame(() => { painted = true; });
      channel.port2.postMessage(0);
    });
    assert(layoutAPI.nodeReads === reads, 'a refresh ran while waiting for one frame');
  };
  const renderWhileMainHidden = () => {
    el('main').style.display = 'none'; renderMain();
    assert(scrollBox().clientWidth === 0 && !/px$/.test(el('serviceTable').style.width), 'table rendered in a hidden container was locked to a pixel width: ' + el('serviceTable').style.width);
    el('main').style.display = '';
  };
  await refresh(); await sleep(0);
  assert(document.querySelector('.home-server-card') && document.querySelectorAll('.header-control-group').length === 3 && document.querySelector('.sidebar-search')?.contains(el('nodeSearch')), 'home/header/sidebar islands are missing');
  await clickNode('n1');
  assert(el('serviceTable') && document.querySelector('.service-table-scroll'), 'scrollable service table missing');
  assert(el('nodeHead').closest('.node-info-island') && el('serviceTable').closest('.service-list-island') && el('nodeHead').closest('.card') !== el('serviceTable').closest('.card'), 'machine and service islands are not separate cards');
  assert(el('siRefreshBtn').closest('.machine-sample-controls') && parseFloat(getComputedStyle(el('siRefreshBtn').closest('.machine-sample-controls')).borderRadius) >= 9, 'collection frequency and refresh are not grouped');
  assert(parseFloat(getComputedStyle(el('svcSelectedStart')).borderRadius) >= 8 && parseFloat(getComputedStyle(el('svcManualSort')).borderRadius) >= 8 && parseFloat(getComputedStyle(el('nodeExportConfig')).borderRadius) >= 8, 'buttons do not share rounded controls');
  assert(getComputedStyle(el('svcSelectedCount')).backgroundColor !== getComputedStyle(el('svcSelectedStart')).backgroundColor, 'selection count lacks its own badge style');
  siBusyNode = ''; await pollSysInfo();
  siBusyNode = ''; await pollSysInfo();
  const tileLabels = [...el('siData').querySelectorAll('.sit-l')].map(item => item.textContent);
  assert(tileLabels.slice(0, 6).join(',') === 'CPU,内存,物理磁盘,磁盘 I/O,网络,受管服务' && el('siData').textContent.includes('1.5 ms') && !el('machineMetrics'), 'inline CPU/memory/physical-disk metrics are missing');
  assert(el('siData').querySelectorAll('.cpu-core-chart rect').length === 4 && el('siData').querySelector('.memory-ring') && el('siData').querySelectorAll('.physical-disk-row').length === 2, 'per-core bars, memory ring, or physical disk bars are missing from machine cards');
  const cpuSummary = el('siData').querySelector('.cpu-summary');
  assert(cpuSummary && Math.abs(cpuSummary.querySelector('b').getBoundingClientRect().top - cpuSummary.querySelector('.lbl').getBoundingClientRect().top) <= 3, 'CPU percentage and core count are not on one line');
  const memoryLines = [...el('siData').querySelectorAll('.memory-amounts span')];
  assert(memoryLines.length === 2 && memoryLines[0].textContent.startsWith('已用：') && memoryLines[1].textContent.startsWith('总计：') && memoryLines[1].getBoundingClientRect().top > memoryLines[0].getBoundingClientRect().top, 'memory amounts are not two labeled lines beside the ring');
  const chartOffsets = [...el('siData').querySelectorAll('.sit')].slice(0, 6).map((tile, index) => {
    const chart = tile.querySelector(['.cpu-core-chart','.memory-inline','.physical-disks-inline','.metric-tile-footer','.metric-tile-footer','.metric-tile-footer'][index]);
    return tile.getBoundingClientRect().bottom - chart.getBoundingClientRect().bottom;
  });
  assert(chartOffsets.every(offset => offset >= 6 && offset <= 16) && Math.max(...chartOffsets) - Math.min(...chartOffsets) <= 3, 'machine charts are not aligned to card bottoms: ' + chartOffsets.join(','));
  const diskList = el('siData').querySelector('.physical-disks-inline');
  const diskTile = diskList.closest('.sit'), lastDisk = diskList.querySelector('.physical-disk-row:last-child');
  assert(diskTile.getBoundingClientRect().bottom - lastDisk.getBoundingClientRect().bottom <= 16, 'physical disk bars still leave empty space below the last row');
  const diskItems = diskList.querySelector('.physical-disk-items');
  diskItems.innerHTML += diskItems.innerHTML + diskItems.innerHTML;
  diskList.scrollTop = diskList.scrollHeight;
  assert(diskList.scrollTop > 0 && getComputedStyle(diskList).scrollbarWidth === 'none', 'physical disk list lost scrolling or still shows a scrollbar');
  assert(el('siData').querySelectorAll('.metric-mini-chart').length === 2, 'disk and network mini charts did not render after two rate samples');
  const compactChart = el('siData').querySelector('.metric-mini-chart'), compactTile = compactChart.closest('.sit');
  assert(compactChart.getAttribute('preserveAspectRatio') === 'none' && Math.abs(compactChart.getBoundingClientRect().width - (compactTile.clientWidth - 16)) <= 2, 'mini chart does not fill the tile width');
  assert(el('siData').querySelector('.metric-count-link')?.textContent.includes('运行中') && !el('siData').querySelector('.metric-open-button'), 'running-count text did not replace the separate trend button');
  assert(!el('machineResourceDrawer'), 'resource monitor still requires a drawer');
  const metricNode = {id:'metrics-fixture',online:true,services:[{name:'business',pid:100,cpu_percent:25,mem_rss:104857600},{name:'worker',pid:101,cpu_percent:10,mem_rss:73400320}]};
  rememberServiceMetrics([{...metricNode,last_seen:'sample-one'}]);
  metricNode.services[0] = {...metricNode.services[0],cpu_percent:40,mem_rss:115343360};
  metricNode.services[1] = {...metricNode.services[1],cpu_percent:12,mem_rss:83886080};
  rememberServiceMetrics([{...metricNode,last_seen:'sample-two'}]); renderServiceMetrics(metricNode);
  const metricRows = [...el('serviceMetricList').querySelectorAll('.service-metric-line:not(.metric-header)')];
  assert(metricRows.length === 2 && el('serviceMetricList').textContent.includes('40.0%') && el('serviceMetricList').querySelectorAll('.metric-spark').length === 4, 'service CPU/memory trends did not render');
  assert(Math.abs(metricRows[0].querySelectorAll('.metric-value')[0].getBoundingClientRect().left - metricRows[1].querySelectorAll('.metric-value')[0].getBoundingClientRect().left) <= 1 && Math.abs(metricRows[0].querySelectorAll('.metric-value')[1].getBoundingClientRect().left - metricRows[1].querySelectorAll('.metric-value')[1].getBoundingClientRect().left) <= 1, 'service CPU and memory columns are not aligned');
  assert(serviceMetricTile(metricNode).includes('metric-spark'), 'service summary mini chart is missing');
  el('siData').querySelector('.metric-count-link').click(); assert(el('serviceMetricsDrawer').classList.contains('open'), 'clicking the running-count text did not open the trend drawer');
  await clickNode('n2'); assert(!el('serviceMetricsDrawer').classList.contains('open'), 'node switch retained another node trend drawer'); await clickNode('n1');
  renderServiceMetrics(nodes.find(node => node.id === 'n1'));

  if (parent.layoutStage === 0) {
    expectedOrder(['alpha', 'beta', 'gamma'], 'default order is not natural name order');
    assert(column('select') && !columnGrip('select') && columnGrip('name'), 'column resize controls are missing or selection column is resizable');

    // Default widths must fill the card the moment the table shows, without waiting for the next periodic refresh.
    assert(!serviceColumnWidths && innerWidth === 1920, 'default-width checks need a fresh 1920 page');
    fillsScroll('default-width table does not fill its card'); flexColumnsExpanded('default columns did not share the spare width');
    // 1. Rendered while another tab is open (node switch, then a refresh), then the service tab shows for the first time.
    setNodeTab('database'); await clickNode('n2');
    assert(el('nodePanelServices').hidden && scrollBox().clientWidth === 0 && !/px$/.test(el('serviceTable').style.width), 'table rendered in a hidden tab was locked to a pixel width: ' + el('serviceTable').style.width);
    setNodeTab('services');
    fillsScroll('table did not fill its card when the service tab first showed after a node switch'); flexColumnsExpanded('columns stayed narrow when the service tab first showed after a node switch');
    assert(serviceTableScroll === scrollBox(), 'the table rebuilt for another node is not the one watched for width changes');
    setNodeTab('proxy'); await refresh();
    assert(el('nodePanelServices').hidden && !/px$/.test(el('serviceTable').style.width), 'refresh in a hidden tab locked the table to a pixel width: ' + el('serviceTable').style.width);
    setNodeTab('services');
    fillsScroll('table did not fill its card when the service tab showed after a hidden refresh'); flexColumnsExpanded('columns stayed narrow when the service tab showed after a hidden refresh');
    await clickNode('n1');
    // 2. Rendered while an outer container is hidden, then the container shows.
    renderWhileMainHidden(); await frame();
    fillsScroll('table did not fill its card after its container became visible'); flexColumnsExpanded('columns were not sized again after the container became visible');
    // The card can also change width with no window resize, e.g. the sidebar hidden for a role.
    const cardWidth = scrollBox().clientWidth;
    el('nodeSidebar').dataset.roleHidden = '1'; await frame();
    assert(scrollBox().clientWidth > cardWidth + 100, 'hiding the sidebar did not widen the card');
    fillsScroll('table did not follow its card when the sidebar was hidden'); flexColumnsExpanded('columns did not follow the card when the sidebar was hidden');
    delete el('nodeSidebar').dataset.roleHidden; await frame();
    assert(scrollBox().clientWidth === cardWidth, 'showing the sidebar again did not restore the card width');
    fillsScroll('table did not follow its card when the sidebar returned');
    // 3. Manual sorting hides the selection column; the default layout must not leave its 38px as a gap.
    el('svcManualSort').click();
    assert(serviceView(selId).reorderMode && !serviceColumnWidths && getComputedStyle(column('select')).display === 'none', 'manual sorting did not start with default widths');
    fillsScroll('manual sorting left a gap beside the default-width table'); flexColumnsExpanded('manual sorting did not share the spare width', 1212);
    setNodeTab('database'); await refresh(); setNodeTab('services');
    fillsScroll('manual sorting table did not fill its card after a hidden refresh');
    renderWhileMainHidden(); await frame();
    fillsScroll('manual sorting table did not fill its card after its container became visible'); flexColumnsExpanded('manual sorting columns were not sized again', 1212);
    el('svcManualSort').click();
    assert(!serviceView(selId).reorderMode, 'manual sorting did not end');
    fillsScroll('leaving manual sorting did not restore the full-width table'); flexColumnsExpanded('leaving manual sorting did not restore the default columns');
    // Resizing columns during manual sorting (when select is hidden at 0px) must keep select at 38px after exiting.
    el('svcManualSort').click();
    assert(serviceView(selId).reorderMode && !serviceColumnWidths, 'manual sorting resize check did not start from default widths');
    const reorderJar = columnWidth('jar');
    columnGrip('jar').dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true }));
    sameWidth('jar', reorderJar + 16, 'keyboard resize in manual sorting did not apply');
    assert(JSON.parse(localStorage.getItem('jp_service_column_widths') || '{}').select === 38, 'keyboard resize in manual sorting persisted a collapsed selection column');
    el('svcManualSort').click();
    assert(!serviceView(selId).reorderMode && el('svcManualSort').textContent === '手动排序', 'manual sorting did not exit after keyboard resize');
    sameWidth('select', 38, 'selection column collapsed after keyboard resize in manual sorting');
    el('svcResetWidths').click(); await frame();
    el('svcManualSort').click();
    assert(serviceView(selId).reorderMode && !serviceColumnWidths, 'manual sorting mouse resize check did not start from default widths');
    columnGrip('jar').dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true }));
    const reorderName = columnWidth('name');
    beginColumnResize('name', 24); await finishColumnResize();
    sameWidth('name', reorderName + 24, 'mouse resize in manual sorting did not apply');
    el('svcManualSort').click();
    assert(!serviceView(selId).reorderMode && el('svcManualSort').textContent === '手动排序', 'manual sorting did not exit after mouse resize');
    sameWidth('select', 38, 'selection column collapsed after keyboard and mouse resize in manual sorting');
    assert(JSON.parse(localStorage.getItem('jp_service_column_widths') || '{}').select === 38, 'persisted column widths did not keep select === 38 after manual sorting resize');
    el('svcResetWidths').click(); await frame();
    assert(!serviceColumnWidths && localStorage.getItem('jp_service_column_widths') === null, 'svcResetWidths did not clear manual-sorting custom widths');
    // Keyboard sizing right after a hidden render starts from the widths on screen.
    renderWhileMainHidden();
    assert(serviceCol('name').style.width === '' && serviceCol('jar').style.width === '' && serviceCol('state').style.width === '82px', 'hidden render did not leave the name and file columns to share the spare width');
    fillsScroll('table rendered in a hidden container did not fill its card before the next frame');
    const shownName = columnWidth('name'), shownJar = columnWidth('jar');
    columnGrip('name').dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true }));
    sameWidth('name', shownName + 16, 'keyboard resize after a hidden render did not start from the shown width'); sameWidth('jar', shownJar, 'keyboard resize after a hidden render moved another column');
    resetServiceColumnWidths(); await frame();
    assert(!serviceColumnWidths && localStorage.getItem('jp_service_column_widths') === null, 'restoring default widths left custom widths behind');
    fillsScroll('restored default widths do not fill the card'); flexColumnsExpanded('restored default widths did not share the spare width');
    // Below the card's minimum the table keeps its minimum width and scrolls; phone cards never overflow.
    await resize(1024);
    renderWhileMainHidden();
    assert(Math.abs(tableWidth() - 1250) <= 2 && scrollBox().scrollWidth > scrollBox().clientWidth, 'narrow desktop table rendered in a hidden container lost its minimum width: ' + tableWidth());
    await frame();
    assert(Math.abs(tableWidth() - 1250) <= 2, 'narrow desktop table changed width after its container became visible: ' + tableWidth());
    beginColumnResize('name', -20); await finishColumnResize();
    assert(serviceColumnWidths && Math.abs(tableWidth() - 1230) <= 2, 'columns dragged below the default total were held at the default minimum width: ' + tableWidth());
    resetServiceColumnWidths();
    assert(!serviceColumnWidths && Math.abs(tableWidth() - 1250) <= 2, 'restoring default widths on a narrow desktop gave the wrong table width: ' + tableWidth());
    el('svcManualSort').click(); renderWhileMainHidden();
    assert(Math.abs(tableWidth() - 1212) <= 2, 'narrow desktop manual sorting table rendered in a hidden container has the wrong minimum width: ' + tableWidth());
    await frame();
    assert(Math.abs(tableWidth() - 1212) <= 2, 'narrow desktop manual sorting table changed width after its container became visible: ' + tableWidth());
    el('svcManualSort').click();
    await resize(390);
    renderWhileMainHidden();
    noOverflow('phone page after a hidden render');
    assert(scrollBox().scrollWidth <= scrollBox().clientWidth + 1 && row('alpha').getBoundingClientRect().right <= scrollBox().getBoundingClientRect().right + 1, 'phone service cards overflow after a hidden render');
    await frame(); noOverflow('phone page one frame after a hidden render');
    el('svcManualSort').click(); renderWhileMainHidden();
    noOverflow('phone manual sorting page after a hidden render');
    await frame(); noOverflow('phone manual sorting page one frame after a hidden render');
    el('svcManualSort').click();
    await resize(1920);
    assert(!serviceColumnWidths && !serviceView(selId).reorderMode && visibleNodeTab() === 'services' && selId === 'n1', 'default-width checks left state behind');
    fillsScroll('default-width table does not fill its card after the viewport checks');

    const initialNameWidth = columnWidth('name');
    const sizing = beginColumnResize('name', 96);
    await refresh(); await sleep(0);
    assert(sizing.isConnected && sizing === columnGrip('name'), 'refresh replaced a column while it was being resized');
    await finishColumnResize();
    sameWidth('name', initialNameWidth + 96, 'mouse resize did not adjust service column width');
    columnGrip('name').click();
    assert(!el('si_name').textContent, 'clicking resize grip also sorted the column');
    const resizedName = columnWidth('name');
    await refresh(); await sleep(0); sameWidth('name', resizedName, 'refresh lost custom column width');
    el('si_name').closest('th').click(); sameWidth('name', resizedName, 'column sort lost custom width');
    el('svcManualSort').click();
    assert(el('svcManualSort').textContent === '完成' && getComputedStyle(el('svcSelectAll').closest('th')).display === 'none' && getComputedStyle(handle('alpha')).display !== 'none', 'manual sorting mode did not swap checkboxes for drag handles');
    const jarWidth = columnWidth('jar');
    columnGrip('jar').dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true }));
    sameWidth('jar', jarWidth + 16, 'keyboard column resize did not use 16px step');
    // The last-update column resizes by mouse and keyboard like the others.
    const updatedWidth = columnWidth('updated_at');
    beginColumnResize('updated_at', 40); await finishColumnResize();
    sameWidth('updated_at', updatedWidth + 40, 'mouse resize did not widen the last-update column');
    assert(!el('si_updated_at').textContent, 'resizing the last-update column also sorted it');
    columnGrip('updated_at').dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true, cancelable: true }));
    sameWidth('updated_at', updatedWidth + 24, 'keyboard resize of the last-update column did not use 16px step');
    beginColumnResize('updated_at', -24); await finishColumnResize();
    sameWidth('updated_at', updatedWidth, 'last-update column did not return to its width');
    const escapedWidth = columnWidth('name'), savedWidths = localStorage.getItem('jp_service_column_widths');
    const escapingGrip = beginColumnResize('name', 180); escapingGrip.focus();
    escapingGrip.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
    await finishColumnResize();
    sameWidth('name', escapedWidth, 'Escape failed to cancel active column resize');
    assert(localStorage.getItem('jp_service_column_widths') === savedWidths, 'cancelled column resize changed persisted widths');
    beginColumnResize('name', -10000); await finishColumnResize();
    assert(columnWidth('name') >= 48, 'column could be resized to an unusable or negative width');
    beginColumnResize('name', escapedWidth - columnWidth('name')); await finishColumnResize();
    parent.expectedColumnWidth = columnWidth('name');
    assert(Math.abs(JSON.parse(localStorage.getItem('jp_service_column_widths')).name - parent.expectedColumnWidth) <= 2, 'column widths were not persisted in browser storage');
    el('existingServiceBtn').click(); serviceTab('add');
    assert(el('serviceDrawer').classList.contains('open') && !el('main').contains(el('addWrap')), 'add-service form did not move to a drawer');
    input('f_name', 'new-service-draft');
    serviceTab('existing');
    input('ex_name', 'existing-draft'); input('ex_jar', 'D:\\\\Project\\\\sso\\\\yx-sso.jar');
    serviceTab('tomcat'); input('tc_name', 'tomcat-draft');
    const addInput = el('f_name'), tomcatInput = el('tc_name');
    for (const width of [1920, 1366, 1024, 768, 683, 390]) {
      await resize(width); noOverflow('node page with existing-service form');
      [...el('siData').querySelectorAll('.sit')].forEach(tile => assert(tile.scrollHeight <= tile.clientHeight + 1, 'compact metric tile clips content at ' + width + ': ' + tile.querySelector('.sit-l')?.textContent));
      if (width === 1920) {
        const selection = document.querySelector('.service-selection-toolbar').getBoundingClientRect();
        const ordering = document.querySelector('.service-order-controls').getBoundingClientRect();
        if (serviceView(selId).reorderMode) assert(getComputedStyle(document.querySelector('.service-selection-toolbar')).display === 'none' && ordering.width > 0, 'sorting mode did not hide selection actions');
        else assert(Math.abs(selection.top - ordering.top) <= 2 && selection.left < ordering.left, 'selection actions and order controls are not on one left/right row');
        const metricHeights = [...el('siData').querySelectorAll('.sit')].map(tile => tile.getBoundingClientRect().height);
        assert(metricHeights.length >= 7 && Math.max(...metricHeights) - Math.min(...metricHeights) <= 1, 'machine statistic tiles are not equal height: ' + metricHeights.join(','));
      }
      if (width > 640) sameWidth('name', parent.expectedColumnWidth, 'viewport resize changed custom column width');
      const wrapper = document.querySelector('.service-table-scroll');
      const bounds = wrapper.getBoundingClientRect(), main = el('main').getBoundingClientRect();
      assert(bounds.left >= main.left && bounds.right <= main.right + 1, 'table scroll area leaves main bounds at ' + width);
      if (width <= 640) {
        const card = row('alpha').getBoundingClientRect(), actions = row('alpha').querySelector('.svc-actions').getBoundingClientRect();
        assert(wrapper.scrollWidth <= wrapper.clientWidth + 1 && actions.left >= card.left && actions.right <= card.right + 1 && row('alpha').querySelector('.svc-name').getBoundingClientRect().width > 100, 'phone rows hide the name or the actions');
      } else if (width <= 1024) {
        assert(wrapper.scrollWidth > wrapper.clientWidth, 'wide table has no internal horizontal scrolling at ' + width);
        wrapper.scrollLeft = 10000; assert(wrapper.scrollLeft > 0, 'table cannot scroll to action buttons at ' + width); wrapper.scrollLeft = 0;
      }
      for (const mode of ['add', 'existing', 'tomcat']) {
        serviceTab(mode); withinViewport(el('serviceDrawer'), 'service drawer exceeds viewport');
        const body = el('serviceDrawer').querySelector('.d-body');
        assert(body.scrollWidth <= body.clientWidth + 1, mode + ' form horizontally overflows drawer at ' + width);
        [...el('serviceDrawer').querySelectorAll('.form-grid input,.form-grid textarea,.form-grid select')].filter(field => field.getClientRects().length).forEach(field => {
          const f = field.getBoundingClientRect(), grid = field.closest('.form-grid').getBoundingClientRect();
          assert(f.left >= grid.left - 1 && f.right <= grid.right + 1 && f.width > 0, 'form input exceeds grid at ' + width + ': ' + field.id);
        });
        [...el('serviceDrawer').querySelectorAll('.d-head button,#serviceDrawerTabs button')].filter(button => button.getClientRects().length).forEach(button => withinViewport(button, 'service drawer tab/close control is unreachable'));
      }
      serviceTab('existing');
      assert(el('ex_name').value === 'existing-draft', 'viewport/tab change lost existing-service draft');
      assert(el('f_name') === addInput && addInput.value === 'new-service-draft' && el('tc_name') === tomcatInput && tomcatInput.value === 'tomcat-draft', 'viewport change lost JAR/Tomcat form input');
    }
    [...el('serviceDrawer').querySelectorAll('.d-head button')].find(button => button.textContent === '关闭').click();
    assert(!el('serviceDrawer').classList.contains('open'), 'service drawer did not close');
    await resize(1366);
    [...row('alpha').querySelectorAll('button')].find(button => button.textContent === '日志').click(); await sleep(320);
    drawerUsable();
    const grip = el('logDrawer').querySelector('.d-resize');
    grip.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true, clientX: 700 }));
    document.dispatchEvent(new MouseEvent('mousemove', { bubbles: true, clientX: -200 }));
    document.dispatchEvent(new MouseEvent('mouseup', { bubbles: true }));
    await sleep(320); drawerUsable();
    await resize(390); drawerUsable();
    grip.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true, clientX: 50 }));
    document.dispatchEvent(new MouseEvent('mousemove', { bubbles: true, clientX: 380 }));
    document.dispatchEvent(new MouseEvent('mouseup', { bubbles: true }));
    await sleep(320); drawerUsable();
    [...el('logDrawer').querySelectorAll('button')].find(button => button.textContent === '关闭').click();
    assert(!el('logDrawer').classList.contains('open'), 'drawer cannot close after viewport resize');
    await resize(1366); noOverflow('closed drawer');

    await drop(startDrag('gamma'), 'alpha', false);
    expectedOrder(['gamma', 'alpha', 'beta'], 'dragging to top did not reorder');
    await drop(startDrag('beta'), 'gamma', true);
    expectedOrder(['gamma', 'beta', 'alpha'], 'dropping in the lower half did not insert after target');
    await drop(startDrag('alpha'), 'gamma', true);
    expectedOrder(['gamma', 'alpha', 'beta'], 'moving a final row after target failed');
    handle('gamma').focus(); await refresh(); await sleep(0);
    assert(document.activeElement === handle('gamma'), 'status refresh lost the focused drag handle');
    document.activeElement.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', altKey: true, bubbles: true, cancelable: true })); await sleep(0);
    expectedOrder(['alpha', 'gamma', 'beta'], 'Alt+ArrowDown did not move service');
    assert(document.activeElement === handle('gamma'), 'keyboard move lost handle focus');
    const drag = startDrag('beta'), reads = layoutAPI.nodeReads;
    await sleep(5200);
    assert(layoutAPI.nodeReads > reads, 'real periodic refresh did not run during drag');
    assert(drag.source.isConnected && drag.source === handle('beta'), 'periodic refresh replaced dragged handle');
    await drop(drag, 'alpha', false);
    expectedOrder(['beta', 'alpha', 'gamma'], 'drop after refresh lost manual order');
    el('svcManualSort').click();
    assert(el('svcManualSort').textContent === '手动排序' && getComputedStyle(el('svcSelectAll').closest('th')).display !== 'none' && getComputedStyle(handle('alpha')).display === 'none', 'done did not restore checkboxes and hide drag handles');
    sameWidth('select', 38, 'done did not restore 38px selection column width');
    assert(JSON.parse(localStorage.getItem('jp_service_column_widths') || '{}').select === 38, 'manual sorting custom widths did not persist select === 38');
    el('svcManualSort').click();

    // Sorting by last update uses the newer of the backend and frontend times.
    const updatedHeading = el('si_updated_at').closest('th');
    assert(updatedHeading.dataset.sort === 'updated_at' && updatedHeading.dataset.col === 'updated_at', 'last-update heading is not tied to its column');
    updatedHeading.click();
    expectedOrder(['beta', 'gamma', 'alpha'], 'last-update ascending sort failed');
    assert(el('si_updated_at').textContent === '▲' && updatedHeading.getAttribute('aria-sort') === 'ascending', 'last-update ascending sort is not shown');
    updatedHeading.click();
    expectedOrder(['alpha', 'gamma', 'beta'], 'last-update descending sort failed');
    assert(el('si_updated_at').textContent === '▼' && updatedHeading.getAttribute('aria-sort') === 'descending', 'last-update descending sort is not shown');
    updatedHeading.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })); await sleep(0);
    expectedOrder(['beta', 'alpha', 'gamma'], 'third last-update sort did not restore manual order');
    assert(!el('si_updated_at').textContent && updatedHeading.getAttribute('aria-sort') === 'none', 'last-update sort indicator stayed after the sort was cleared');

    el('si_name').closest('th').click();
    expectedOrder(['alpha', 'beta', 'gamma'], 'name ascending sort failed');
    assert(handle('alpha').disabled && !handle('alpha').draggable && el('svcOrderHint').textContent.trim(), 'column sort does not explain disabled manual dragging');
    await drop(startDrag('gamma'), 'alpha', false);
    expectedOrder(['alpha', 'beta', 'gamma'], 'column-sorted rows accepted a manual drag');
    el('si_name').closest('th').click();
    expectedOrder(['gamma', 'beta', 'alpha'], 'name descending sort failed');
    el('si_name').closest('th').click();
    expectedOrder(['beta', 'alpha', 'gamma'], 'third header click did not restore manual order');
    el('si_name').closest('th').click(); el('svcManualSort').click();
    expectedOrder(['beta', 'alpha', 'gamma'], 'manual-order button did not restore order');

    input('svcSearch', 'alpha');
    expectedOrder(['alpha'], 'service filter failed');
    assert(handle('alpha').disabled && !handle('alpha').draggable && /筛选|过滤/.test(handle('alpha').title + el('svcOrderHint').textContent), 'filtered drag has no disabled state or explanation');
    await keyMove('alpha', 'ArrowUp');
    input('svcSearch', '');
    expectedOrder(['beta', 'alpha', 'gamma'], 'filtered keyboard action changed manual order');

    const crossNodeDrag = startDrag('beta');
    await clickNode('n2');
    sameWidth('name', parent.expectedColumnWidth, 'node switch lost shared column width');
    await drop(crossNodeDrag, 'echo', true);
    expectedOrder(['delta', 'echo', 'foxtrot'], 'an old node drag changed the newly selected node');
    el('svcManualSort').click();
    await drop(startDrag('foxtrot'), 'delta', false);
    expectedOrder(['foxtrot', 'delta', 'echo'], 'second node drag failed');
    el('si_name').closest('th').click(); el('si_name').closest('th').click();
    expectedOrder(['foxtrot', 'echo', 'delta'], 'second-node descending sort failed');
    await clickNode('n1');
    expectedOrder(['beta', 'alpha', 'gamma'], 'switching nodes overwrote node-specific order');
    layoutAPI.nodes[0].services = layoutAPI.nodes[0].services.filter(service => service.name !== 'alpha');
    layoutAPI.nodes[0].services.push(parent.makeLayoutService('zulu'));
    await refresh();
    expectedOrder(['beta', 'gamma', 'zulu'], 'service removal/addition did not preserve surviving order and append new service');
    assert(layoutAPI.calls.every(call => call.method === 'GET'), 'sorting unexpectedly sent mutation API calls');
    stopTimers(); parent.advanceLayoutStage(); return;
  }

  if (parent.layoutStage === 1) {
    expectedOrder(['beta', 'gamma', 'zulu'], 'real page reload lost manual order');
    sameWidth('name', parent.expectedColumnWidth, 'page reload lost custom column width');
    await clickNode('n2');
    expectedOrder(['foxtrot', 'echo', 'delta'], 'real page reload lost per-node column sort');
    el('svcManualSort').click();
    expectedOrder(['foxtrot', 'delta', 'echo'], 'reload lost underlying manual order');
    el('svcResetOrder').click();
    expectedOrder(['delta', 'echo', 'foxtrot'], 'restore-default button did not clear manual order');
    await clickNode('n1');
    const customTableWidth = el('serviceTable').getBoundingClientRect().width;
    el('svcResetWidths').click();
    const storedAfterReset = JSON.parse(localStorage.getItem('jp_service_column_widths') || '{}');
    assert(!storedAfterReset || !Object.keys(storedAfterReset).length, 'restore-column-widths button retained custom settings');
    assert(el('serviceTable').getBoundingClientRect().width < customTableWidth, 'restore-column-widths button did not restore default layout');
    const defaultNameWidth = columnWidth('name');
    await resize(1920);
    assert(columnWidth('name') > defaultNameWidth, 'default columns no longer adapt to available width: before=' + defaultNameWidth + ', after=' + columnWidth('name') + ', viewport=' + innerWidth + ', tableParent=' + el('serviceTable').parentElement.clientWidth);
    await resize(1366);
    const setItem = Storage.prototype.setItem;
    Storage.prototype.setItem = function () { throw new Error('Quota exceeded'); };
    try {
      el('svcManualSort').click();
      await keyMove('zulu', 'ArrowUp');
      expectedOrder(['beta', 'zulu', 'gamma'], 'storage write failure prevented in-memory sorting');
      await refresh();
      expectedOrder(['beta', 'zulu', 'gamma'], 'refresh lost order after storage write failure');
      const beforeResize = columnWidth('name');
      beginColumnResize('name', 32); await finishColumnResize();
      sameWidth('name', beforeResize + 32, 'storage write failure prevented resizing columns');
      await refresh(); sameWidth('name', beforeResize + 32, 'refresh lost in-memory widths after storage write failure');
    } finally { Storage.prototype.setItem = setItem; }
    assert(layoutAPI.calls.every(call => call.method === 'GET'), 'sorting with unavailable storage mutated backend');
    stopTimers(); parent.advanceLayoutStage(); return;
  }

  expectedOrder(['beta', 'gamma', 'zulu'], 'storage read failure prevented rendering default order');
  el('svcManualSort').click();
  await drop(startDrag('zulu'), 'beta', false);
  expectedOrder(['zulu', 'beta', 'gamma'], 'storage unavailable prevented drag ordering');
  await keyMove('zulu', 'ArrowDown');
  expectedOrder(['beta', 'zulu', 'gamma'], 'storage unavailable prevented keyboard ordering');
  el('svcResetOrder').click();
  expectedOrder(['beta', 'gamma', 'zulu'], 'storage unavailable prevented resetting order');
  assert(layoutAPI.calls.every(call => call.method === 'GET'), 'sorting emitted backend mutations');
  setNodeTab('database'); layoutAPI.withDB = true; await loadDBs(); await sleep(0); await resize(390);
  noOverflow('long database connection list');
  const dbTable = document.querySelector('#dbWrap .table-scroll');
  assert(dbTable && dbTable.scrollWidth > dbTable.clientWidth, 'long database table cannot scroll internally');
  [...el('dbWrap').querySelectorAll('button')].find(button => button.textContent === '查询').click(); await sleep(120);
  input('dbQ', 'SELECT 1');
  [...el('dbDrawer').querySelectorAll('button')].find(button => button.textContent === '执行').click(); await sleep(0);
  withinViewport(el('dbDrawer'), 'query drawer exceeds viewport'); withinViewport(el('dbQ'), 'query input exceeds viewport');
  assert(el('dbBody').scrollWidth <= el('dbBody').clientWidth + 1, 'long query result overflows drawer body');
  const resultTable = document.querySelector('#dbResult .table-scroll');
  assert(resultTable && resultTable.scrollWidth > resultTable.clientWidth, 'long query result has no internal table scrolling');
  [...el('dbDrawer').querySelectorAll('button')].forEach(button => withinViewport(button, 'query drawer action is clipped'));
  [...el('dbDrawer').querySelectorAll('button')].find(button => button.textContent === '关闭').click();
  document.querySelector('header h1').click(); await sleep(0);
  assert(serviceTableScroll === null, 'the service table removed with the machine page is still watched for width changes');
  await loadServerInfo();
  assert(el('svData').querySelectorAll('.cpu-core-chart rect').length === 4 && el('svData').querySelector('.memory-ring') && el('svData').querySelectorAll('.physical-disk-row').length === 2, 'server home resource cards did not show the same inline charts');
  assert(el('svData').querySelector('.cpu-summary') && [...el('svData').querySelectorAll('.memory-amounts span')].map(line => line.textContent.slice(0, 3)).join(',') === '已用：,总计：', 'server home CPU or memory labels differ from Agent cards');
  assert([...el('svData').querySelectorAll('.sit')].slice(0, 3).every(tile => tile.getBoundingClientRect().bottom - tile.querySelector('.cpu-core-chart,.memory-inline,.physical-disks-inline').getBoundingClientRect().bottom <= 16), 'server resource charts are not bottom-aligned');
  nodes.push({id:'arm-layout',name:'ARM node',os:'linux',arch:'arm64',version:'0.21.0',online:true,preserve_upgrade:true,services:[]});
  batchUpOpen = true; renderBatchUp();
  assert([...document.querySelectorAll('.batch-platform-head strong')].map(item => item.textContent).join(',') === 'linux/amd64,linux/arm64,windows/amd64', 'batch upgrade platform cards are not left/middle/right');
  if (!dialOpen) toggleDial(); await sleep(0);
  el('svAuditTile').click(); await sleep(0);
  assert(el('auditDrawer').classList.contains('open'), 'the operation record tile did not open its drawer');
  assert(el('dialEp') && el('auditTbody') && el('auditTbody').children.length, 'home dial/audit fixtures did not render');
  // In the drawer only the list scrolls: the buttons and filter stay at the top, the note at the bottom, the header held.
  el('auditTbody').innerHTML = el('auditTbody').innerHTML.repeat(80);
  const auditList = document.querySelector('#auditWrap .audit-list'), auditBody = el('auditDrawer').querySelector('.d-body');
  auditList.scrollTop = auditList.scrollHeight;
  const drawerBox = el('auditDrawer').getBoundingClientRect(), inDrawer = node => { const box = node.getBoundingClientRect(); return box.height > 0 && box.top >= drawerBox.top && box.bottom <= drawerBox.bottom + 1; };
  assert(auditList.scrollHeight > auditList.clientHeight && auditList.scrollTop > 0 && auditBody.scrollTop === 0, 'the list does not scroll on its own');
  assert(inDrawer(document.querySelector('#auditWrap .audit-toolbar')) && inDrawer(document.querySelector('#auditWrap .audit-foot')) && !auditList.contains(document.querySelector('#auditWrap .audit-foot')), 'toolbar or note scrolled away');
  assert(getComputedStyle(auditList.querySelector('thead th')).position === 'sticky' && inDrawer(auditList.querySelector('thead th')), 'list header not held');
  closeDrawers();
  for (const width of [1920, 1366, 1024, 768, 683, 390]) {
    await resize(width); noOverflow('home page');
    if (width === 1920) {
      const bounds = [...document.querySelectorAll('.batch-platform')].map(card => card.getBoundingClientRect());
      assert(bounds.length === 3 && bounds[0].left < bounds[1].left && bounds[1].left < bounds[2].left && Math.max(...bounds.map(rect => rect.top)) - Math.min(...bounds.map(rect => rect.top)) < 2, 'platform cards are not in three desktop columns');
      assert(Math.abs(el('batchUpWrap').querySelector('.card').getBoundingClientRect().width - document.querySelector('.home-operation-card').getBoundingClientRect().width) <= 2, 'batch upgrade island does not fill the available main width');
    }
  }
  const dialInput = el('dialEp').getBoundingClientRect(), dialCard = el('dialWrap').getBoundingClientRect();
  assert(dialInput.left >= dialCard.left && dialInput.right <= dialCard.right, 'dial input exceeds mobile card');
  const auditTable = document.querySelector('#auditWrap .table-scroll');
  assert(auditTable && auditTable.scrollWidth > auditTable.clientWidth, 'long audit table has no internal horizontal scrolling');
  stopTimers(); parent.document.documentElement.setAttribute('data-layout-test', 'PASS');
})().catch(error => { parent.document.documentElement.setAttribute('data-layout-test', 'FAIL'); const out = parent.document.createElement('pre'); out.id = 'layout-test-error'; out.textContent = 'Stage ' + parent.layoutStage + ': ' + error.stack; parent.document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-layout-ui-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    const inner = html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>');
    const innerLiteral = JSON.stringify(inner).replace(/</g, '\\u003c');
    fs.writeFileSync(page, `<!DOCTYPE html><html><body style="margin:0"><script>
window.layoutStage = 0;
window.layoutUpdateTimes = { alpha: [1797590000000, 1797500000000], beta: [1797400000000, 1797450000000], gamma: [1797300000000, 1797480000000] };
window.makeLayoutService = name => ({ name, backend_updated_at: (layoutUpdateTimes[name] || [])[0], frontend_updated_at: (layoutUpdateTimes[name] || [])[1], label: '业务服务说明与环境标记'.repeat(4), state: 'stopped', jar: 'D:/Project/' + 'long-directory/'.repeat(12) + name + '.jar', web_dirs: ['D:/Project/' + 'long-web-directory/'.repeat(8)], pid: 0, mem_rss: 0, uptime_sec: 0, restarts: 0 });
window.layoutFixture = [
 { id: 'n1', name: 'windows-production-server-with-a-long-hostname', label: '线上节点中文备注'.repeat(5), os: 'windows', arch: 'amd64', version: '0.21.0', data_dir: 'D:/Program Files/JarPilot/' + 'long-data-directory/'.repeat(8), online: true, existing_services: true, service_update_times: true, services: ['gamma', 'alpha', 'beta'].map(makeLayoutService) },
 { id: 'n2', name: 'second-node', os: 'linux', arch: 'amd64', version: '0.21.0', data_dir: '/var/lib/jarpilot', online: true, existing_services: true, services: ['echo', 'foxtrot', 'delta'].map(makeLayoutService) }
];
const frame = document.createElement('iframe'); frame.style.border = '0'; frame.style.display = 'block'; document.body.appendChild(frame);
window.resizeLayoutFrame = (width, height) => { frame.style.width = width + 'px'; frame.style.height = height + 'px'; };
window.advanceLayoutStage = () => { layoutStage++; setTimeout(() => { frame.srcdoc = ${innerLiteral}; }, 0); };
resizeLayoutFrame(1920, 900); frame.srcdoc = ${innerLiteral};
</script></body></html>`);
    if (process.env.JARPILOT_UI_ARTIFACTS) {
      const artifactDir = path.resolve(process.env.JARPILOT_UI_ARTIFACTS);
      fs.mkdirSync(artifactDir, { recursive: true });
      const preview = `<script>(async () => {
        const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
        await refresh(); await sleep(0); selNode('n1'); await sleep(0);
        if (parent.layoutPreviewMode === 'table') {
          [...document.querySelectorAll('.svc-select')].find(input => input.dataset.service === 'alpha').click();
        } else {
          document.getElementById('existingServiceBtn').click();
          document.getElementById('ex_name').value = 'yx-sso';
          document.getElementById('ex_jar').value = 'D:/Project/sso/yx-sso.jar';
        }
        applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
      })();</script>`;
      const previewInner = html.replace('<script>', setup + '<script>').replace('</body>', preview + '</body>');
      const previewLiteral = JSON.stringify(previewInner).replace(/</g, '\\u003c');
      const outer = fs.readFileSync(page, 'utf8').split(innerLiteral).join(previewLiteral);
      for (const [name, width] of [['desktop', 1920], ['mobile', 390], ['table', 1920]]) {
        const file = path.join(artifactDir, name + '.html');
        fs.writeFileSync(file, outer.replace('window.layoutStage = 0;', 'window.layoutStage = 0; window.layoutPreviewMode = ' + JSON.stringify(name) + ';').replace('resizeLayoutFrame(1920, 900);', 'resizeLayoutFrame(' + width + ', 900);'));
        console.log('Preview: ' + file);
      }
    }
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--allow-file-access-from-files', '--window-size=1920,1080', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=24000', 'file://' + page], { detached: process.platform !== 'win32' });
      let stdout = '', stderr = '', done = false;
      const finish = error => {
        if (done) return; done = true; clearTimeout(timer);
        const complete = () => { clearTimeout(shutdown); error ? reject(error) : resolve({ stdout, stderr }); };
        const kill = signal => { try { process.platform === 'win32' ? child.kill(signal) : process.kill(-child.pid, signal); } catch (e) {} };
        const shutdown = setTimeout(() => { kill('SIGKILL'); complete(); }, 2000);
        child.once('close', complete); kill('SIGTERM');
      };
      const timer = setTimeout(() => finish(new Error('Browser timed out: ' + stderr)), 40000);
      child.stdout.on('data', data => { stdout += data; if (stdout.includes('</html>')) finish(); });
      child.stderr.on('data', data => { stderr += data; }); child.on('error', finish);
      child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
    });
    if (!result.stdout.includes('data-layout-test="PASS"')) { const failure = result.stdout.match(/<pre id="layout-test-error">([\s\S]*?)<\/pre>/); throw new Error(failure ? failure[1] : result.stderr || 'Tests did not finish'); }
    console.log('PASS: 1920/1366/1024/768/683/390 CSS viewports; internal service/DB/audit table scrolling; JAR/Tomcat/existing drawer tabs; reachable resized drawers; mobile dial/query; mouse/keyboard column sizing, Escape cancellation, reset/adaptive defaults, shared persistence and storage failure; default widths filling the card right after hidden-tab and hidden-container renders, sidebar width changes and manual sorting; real row drag/keyboard and header clicks; refresh during resize/drag/focus; filters; per-node persisted ordering across page reload; service additions/removals; no sorting mutation APIs.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
