// node scripts/test-audit-query-ui.js; optional BROWSER_BIN points to Chrome/Chromium.
// The operation record drawer: the latest 100 entries filtered in the page, and
// the search of everything recorded, by time and keyword, answered by the Server.
// SCREENSHOT=/path/to.png saves the drawer after a search instead of running the
// checks; WIDTH=390 sets the width of the page.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
const evil = '<img src=x onerror="window.injected=1">';
const role = parent.auditRole;
const audited = (time, path, more) => ({ time, role: 'admin', username: 'admin', ip: '10.0.0.7', method: 'POST', path, status: 200, ...more });
const secret = role === 'admin' ? { command: 'systemctl status old ' + evil, request: { timeout_seconds: 60 } } : {};
// calls: the reads of the record. answer: what a search returns. hold: reads wait for it, holdClear: the clearing does.
window.au = { calls: [], signals: [], toasts: [], hold: null, failure: null, holdClear: null, clearFailure: null,
  recent: [audited('2026-12-23 09:00:00', '/api/nodes/n1/services/order/restart'), audited('2026-12-23 08:00:00', '/api/nodes/n1/web-proxy', { ip: '10.0.0.8' }), audited('2026-12-22 08:00:00', '/api/users')],
  answer: { full: true, total: 2, truncated: false, limit: 2000, scanned_days: 42, entries: [
    audited('2026-10-02 23:59:55', '/api/nodes/n1/terminal/start', { command_id: 'c1', exit: { code: 2 }, duration_ms: 10000, end_time: '2026-10-03 00:00:05', ...secret }),
    audited('2026-10-01 08:00:00', '/api/nodes/n1/terminal/start', { command_id: 'c2' })] } };
const reply = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.fetch = async (url, options = {}) => {
  if (url === '/api/me') return reply({ role, username: role });
  if (url === '/api/nodes') return reply([{ id: 'n1', name: 'app-host-01', label: '生产应用', os: 'linux', arch: 'amd64', version: '0.68.6', online: true, services: [] }]);
  if (url === '/api/node-groups') return reply({ groups: [] });
  if (url === '/api/server/info') return reply({ version: '0.68.6', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/operations') return reply({ active: [], recent: [], upgrade: { state: 'idle' } });
  if (url.startsWith('/api/events')) return reply({ events: [], pending: 0 });
  if (url === '/api/dial') return reply({ endpoints: [] });
  if (url === '/api/children') return reply({ children: [] });
  if (url === '/api/audit/clear') { if (au.holdClear) await au.holdClear; if (au.clearFailure) return reply({ error: au.clearFailure }, 400); au.recent = [audited('2026-12-23 10:00:00', '/api/audit/clear')]; au.answer = { ...au.answer, total: 1, entries: au.recent }; return reply({ result: 'ok' }); }
  if (url.startsWith('/api/audit')) {
    au.calls.push(url); au.signals.push(options.signal);
    const data = JSON.parse(JSON.stringify(url.includes('all=1') ? au.answer : { entries: au.recent })), failure = au.failure;
    if (au.hold) await au.hold;
    if (failure === 'network') throw new TypeError('Failed to fetch');
    return failure ? reply({ error: failure }, 500) : reply(data);
  }
  return reply({});
};
window.confirm = () => true;
try { localStorage.clear(); sessionStorage.clear(); localStorage.setItem('jp_refresh_ms', '0'); localStorage.setItem('jp_sv_ms', '0'); } catch (e) {}
</script>`;

const open = `
  const assert = (value, message) => { if (!value) throw new Error(message); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const tick = async () => { for (let i = 0; i < 8; i++) await sleep(0); };
  const el = id => document.getElementById(id);
  const still = document.createElement('style'); still.textContent = '* { transition: none !important; animation: none !important; }'; document.head.appendChild(still);
  for (let i = 0; i < 200 && !myRole; i++) await sleep(10);
  await refresh(); await tick(); await loadServerInfo(); await tick();`;

const run = `<script>
(async () => {${open}
  const plainToast = toast; window.toast = toast = (message, bad) => { au.toasts.push(message); plainToast(message, bad); };
  const admin = role === 'admin';
  const rows = () => [...el('auditTbody').querySelectorAll('tr:not(.audit-none)')];
  const list = () => document.querySelector('#auditWrap .audit-list');
  const foot = () => el('auditFoot').textContent;
  const visible = node => !!node && node.getClientRects().length > 0;
  const quick = label => [...el('auditFullBar').querySelectorAll('[data-audit-days]')].find(button => button.textContent === label);
  const pressed = () => [...el('auditFullBar').querySelectorAll('[aria-pressed="true"]')].map(button => button.textContent).join();
  const type = value => { el('auditFilter').value = value; el('auditFilter').dispatchEvent(new InputEvent('input', { bubbles: true })); };
  const setTime = (id, value) => { el(id).value = value; el(id).dispatchEvent(new Event('change', { bubbles: true })); };
  const enter = (id, more) => el(id).dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true, ...more }));
  const reload = () => [...el('auditDrawer').querySelectorAll('.d-head button')].find(button => button.textContent === '刷新').click();
  // What a read asked for, decoded.
  const asked = url => { const p = new URL(url, 'http://test.local').searchParams; return ['all', 'from', 'to', 'q', 'n'].filter(key => p.has(key)).map(key => key + '=' + p.get(key)).join(' '); };
  const next = async (action, want, message) => {
    const before = au.calls.length; await action(); await tick();
    const got = au.calls.slice(before).map(asked);
    assert(got.length === 1 && got[0] === want, message + ': asked ' + JSON.stringify(got) + ', want ' + want);
  };
  const quiet = async (action, message) => { const before = au.calls.length; await action(); await tick(); assert(au.calls.length === before, message + ': asked ' + au.calls.slice(before)); };

  // ---- the latest 100, filtered in the page ----
  await next(() => el('svAuditTile').click(), 'n=100', 'opening the drawer');
  assert(el('auditDrawer').classList.contains('open') && rows().length === 3 && visible(el('auditFullBtn')) && !visible(el('auditFullBar')), 'the drawer does not open with the latest entries');
  assert(!!el('clearAuditBtn') === admin && foot().includes('最近 100 条') && foot().includes('查询全量记录') && foot().includes('audit-YYYY-MM.zip'), 'toolbar or note: ' + foot());
  await quiet(async () => { type('网页代理'); assert(rows().length === 1 && rows()[0].textContent.includes('[生产应用] 开启机器网页代理'), 'not filtered at once'); enter('auditFilter'); await sleep(400); }, 'filtering the latest entries');
  type('旧操作'); assert(rows().length === 0 && el('auditTbody').textContent.includes('查询全量记录'), 'no match among the latest does not point to the search: ' + el('auditTbody').textContent);

  // ---- into the search: the word in the filter goes along, no time limit ----
  const fields = ['auditFilter', 'auditFrom', 'auditTo'].map(el);
  const same = message => assert(fields.every((field, i) => field === el(['auditFilter', 'auditFrom', 'auditTo'][i]) && field.isConnected), message + ': the fields were built anew');
  await next(() => el('auditFullBtn').click(), 'all=1 q=旧操作', 'entering the search');
  same('entering the search');
  assert(visible(el('auditFullBar')) && !visible(el('auditFullBtn')) && el('auditFilter').value === '旧操作' && el('auditFrom').type === 'datetime-local' && el('auditTo').type === 'datetime-local' && pressed() === '全部时间', 'controls of the search: ' + pressed());
  assert(['今天', '近 7 天', '近 30 天', '全部时间'].every(label => visible(quick(label))) && visible(el('auditQueryBtn')) && visible(el('auditRecentBtn')) && !!el('clearAuditBtn') === admin, 'a control is missing');
  assert(el('auditWrap').querySelector('.audit-toolbar').contains(el('auditFullBar')) && !list().contains(el('auditFullBar')), 'the controls would scroll away');
  assert(rows().length === 2 && foot() === '全量查询：共匹配 2 条记录（已检索 42 天日志，含归档 zip）', 'result: ' + rows().length + ' ' + foot());
  // The Server has filtered already; its rows are shown as they come, a command with how it ended.
  assert(rows()[0].querySelector('.tag.FAIL').textContent === '退出码 2' && rows()[0].textContent.includes('10.0 秒') && rows()[1].querySelector('.tag').textContent === '已开始', 'ended and running commands: ' + rows()[0].textContent);
  assert(!el('auditTbody').querySelector('img') && !window.injected, 'a command became markup');

  // ---- times, the quick ranges, Enter, the button and the refresh ----
  await next(() => setTime('auditFrom', '2026-10-01T08:30'), 'all=1 from=2026-10-01T08:30 q=旧操作', 'choosing the start');
  assert(pressed() === '', 'a quick range is marked for times of its own: ' + pressed());
  await next(() => setTime('auditTo', '2026-10-31T18:00'), 'all=1 from=2026-10-01T08:30 to=2026-10-31T18:00 q=旧操作', 'choosing the end');
  await next(() => el('auditQueryBtn').click(), 'all=1 from=2026-10-01T08:30 to=2026-10-31T18:00 q=旧操作', 'the button');
  await next(reload, 'all=1 from=2026-10-01T08:30 to=2026-10-31T18:00 q=旧操作', 'the refresh');
  for (const id of ['auditFilter', 'auditFrom', 'auditTo']) await next(() => enter(id), 'all=1 from=2026-10-01T08:30 to=2026-10-31T18:00 q=旧操作', 'Enter in ' + id);
  await quiet(() => enter('auditFilter', { isComposing: true }), 'Enter that picks a word of the input method');
  const day = back => { const d = new Date(); d.setDate(d.getDate() - back); return d.getFullYear() + '-' + String(d.getMonth() + 1).padStart(2, '0') + '-' + String(d.getDate()).padStart(2, '0'); };
  for (const [label, back] of [['今天', 0], ['近 7 天', 6], ['近 30 天', 29]]) {
    await next(() => quick(label).click(), 'all=1 from=' + day(back) + 'T00:00 to=' + day(0) + 'T23:59 q=旧操作', label);
    assert(pressed() === label && el('auditFrom').value === day(back) + 'T00:00', label + ' is not marked or filled in: ' + pressed());
  }
  await next(() => quick('全部时间').click(), 'all=1 q=旧操作', '全部时间');
  assert(!el('auditFrom').value && !el('auditTo').value && pressed() === '全部时间', 'times kept');

  // ---- typing: one search after a pause, the caret and the input method left alone ----
  el('auditFilter').focus();
  await next(async () => { type('from'); await sleep(100); type('from ord'); await sleep(100); type(' from orders & 100% '); el('auditFilter').setSelectionRange(6, 6); await sleep(350); }, 'all=1 q=from orders & 100%', 'typing');
  same('typing');
  assert(document.activeElement === el('auditFilter') && el('auditFilter').selectionStart === 6 && el('auditFilter').value === ' from orders & 100% ', 'the search took the focus, the caret or the text');
  await quiet(async () => { type('z'); el('auditFilter').value = 'zhong'; el('auditFilter').dispatchEvent(new InputEvent('input', { bubbles: true, isComposing: true })); await sleep(400); }, 'half a word of the input method');
  await next(async () => { el('auditFilter').value = '终端'; el('auditFilter').dispatchEvent(new CompositionEvent('compositionend', { bubbles: true })); await sleep(350); }, 'all=1 q=终端', 'the finished word');
  await next(async () => { type('终端命令'); enter('auditFilter'); await sleep(400); }, 'all=1 q=终端命令', 'Enter does not wait for the pause, nor ask twice');

  // ---- times the wrong way round are not sent ----
  await next(() => setTime('auditFrom', '2026-10-02T00:00'), 'all=1 from=2026-10-02T00:00 q=终端命令', 'a start again');
  const kept = el('auditTbody').innerHTML; au.toasts = [];
  await quiet(() => setTime('auditTo', '2026-10-01T00:00'), 'an end before the start');
  assert(foot().includes('开始时间不能晚于结束时间') && el('auditFoot').classList.contains('err-text') && el('auditTo').getAttribute('aria-invalid') === 'true' && el('auditTbody').innerHTML === kept, 'not said, or the list was lost: ' + foot());
  await quiet(() => el('auditQueryBtn').click(), 'the button with such times'); assert(au.toasts.join() === '开始时间不能晚于结束时间', 'toast: ' + au.toasts);
  await next(() => setTime('auditTo', '2026-10-02T00:00'), 'all=1 from=2026-10-02T00:00 to=2026-10-02T00:00 q=终端命令', 'the same minute');
  assert(!el('auditFoot').classList.contains('err-text') && el('auditTo').getAttribute('aria-invalid') === 'false', 'the error stays');

  // ---- nothing found: everything is still there to try again ----
  const found = au.answer; au.answer = { ...found, total: 0, entries: [], scanned_days: 1 };
  await next(async () => { type('没有这个'); await sleep(350); }, 'all=1 from=2026-10-02T00:00 to=2026-10-02T00:00 q=没有这个', 'a word that is not there');
  assert(rows().length === 0 && el('auditTbody').textContent === '未找到符合条件的操作记录' && foot().includes('共匹配 0 条') && [...fields, el('auditQueryBtn'), quick('今天')].every(visible) && list().querySelector('thead'), 'nothing found: ' + el('auditWrap').textContent);
  same('nothing found'); assert(document.activeElement === el('auditFilter'), 'nothing found took the focus');
  au.answer = { ...found, total: 4321, truncated: true };
  await next(async () => { type(''); quick('全部时间').click(); await sleep(400); }, 'all=1', 'trying again');
  assert(rows().length === 2 && foot() === '全量查询：共匹配 4321 条记录，当前显示最新 2 条；请缩小时间范围或补充过滤关键字', 'more than is shown: ' + foot());
  au.answer = found;

  // ---- detail of a searched entry ----
  const details = rows().map(row => [...row.querySelectorAll('button')].find(button => button.textContent === '详情'));
  assert(details.every(button => !!button === admin), 'detail buttons for ' + role);
  if (admin) {
    details[0].click(); const text = el('auditDetailBody').textContent;
    assert(el('auditDetailDialog').open && text.includes('2026-10-02 23:59:55') && text.includes('结束时间2026-10-03 00:00:05') && text.includes('结果退出码 2') && text.includes('耗时10.0 秒') && text.includes('systemctl status old <img') && text.includes('"timeout_seconds": 60') && !el('auditDetailBody').querySelector('img'), 'detail: ' + text);
    closeAuditDetail();
  }

  // ---- under way is only what gets an end later; what a manager reads of a batch has no result ----
  const step = (action, more) => audited('2026-10-05 08:00:00', '/api/nodes/n1/' + action, { command_id: 'b1', ...more });
  au.answer = { ...found, total: 7, entries: [step('system-packages/cancel'), step('system-packages/preflight'), step('system-packages/install'), step('terminal/start', { command_id: 'c3' }), step('terminal', { command_id: 'c4' }),
    step('system-packages/preflight', { status: 502 }), step('terminal/start', { command_id: 'c5', status: 502 })] };
  await next(() => el('auditQueryBtn').click(), 'all=1', 'a batch');
  const outcomes = rows().map(row => row.querySelector('td:nth-child(5) .tag').textContent).join();
  assert(outcomes === '200,200,已开始,已开始,已开始,502,502', 'started or done: ' + outcomes);
  assert(auditEntries.map(auditResultText).join() === '完成,完成,已开始,已开始,已开始,失败（HTTP 502）,失败（HTTP 502）', 'started or done, in words: ' + auditEntries.map(auditResultText));
  if (admin) for (const [index, want] of [[0, '结果HTTP 200（成功）'], [1, '结果HTTP 200（成功）'], [2, '结果已开始（'], [3, '结果已开始（'], [5, '结果HTTP 502（失败）']]) {
    openAuditDetail(index); assert(el('auditDetailBody').textContent.includes(want), 'detail ' + index + ': ' + el('auditDetailBody').textContent); closeAuditDetail();
  }
  au.answer = found; await next(() => el('auditQueryBtn').click(), 'all=1', 'after the batch');

  // ---- an earlier answer that comes late, and failures ----
  let release; au.hold = new Promise(resolve => { release = resolve; });
  const plenty = { ...found, total: 1, entries: [found.entries[1]] };
  type('慢'); enter('auditFilter'); await tick(); assert(foot().includes('正在查询') && rows().length === 2, 'the list is gone while a search runs: ' + foot());
  au.hold = null; au.answer = plenty; type('快'); enter('auditFilter'); await tick();
  assert(rows().length === 1 && au.signals.at(-2).aborted && !au.signals.at(-1).aborted, 'the newer answer is not shown, or the earlier search goes on'); release(); await tick();
  assert(rows().length === 1 && foot().includes('共匹配 1 条'), 'an earlier answer replaced a newer one: ' + foot());
  for (const [failure, shown] of [['磁盘读取失败 ' + evil, '磁盘读取失败 <img'], ['network', 'Failed to fetch']]) {
    au.failure = failure; au.toasts = []; const before = el('auditTbody').innerHTML; el('auditQueryBtn').click(); await tick();
    assert(au.toasts.length === 1 && au.toasts[0].includes(shown) && el('auditTbody').innerHTML === before && el('auditFilter').value === '快' && foot().includes('此前的内容') && !el('auditFoot').querySelector('img'), 'a failed search: ' + au.toasts + ' ' + foot());
  }
  au.failure = null; await next(() => el('auditQueryBtn').click(), 'all=1 q=快', 'after a failure'); assert(foot().includes('共匹配 1 条') && !el('auditFoot').classList.contains('err-text'), 'the failure stays: ' + foot());
  au.answer = found;

  // ---- back to the latest 100 ----
  await next(() => { type('网页'); el('auditRecentBtn').click(); return sleep(400); }, 'n=100', 'back to the latest');
  same('back to the latest');
  assert(!visible(el('auditFullBar')) && visible(el('auditFullBtn')) && rows().length === 1 && foot().includes('最近 100 条'), 'not back: ' + rows().length + ' ' + foot());
  await quiet(async () => { type(''); await sleep(400); }, 'filtering again'); assert(rows().length === 3, 'the filter does not work in the page again');
  await next(reload, 'n=100', 'the refresh of the latest');

  // ---- closing gives up the search; the drawer opens with the latest again ----
  for (const leave of [() => closeDrawers(), () => openEventsDrawer()]) {
    el('auditFullBtn').click(); await tick(); setTime('auditFrom', '2026-10-01T00:00'); await tick();
    au.hold = new Promise(resolve => { release = resolve; }); type('走'); enter('auditFilter'); await tick(); type('走了');
    const before = au.calls.length; leave(); assert(au.signals.at(-1).aborted, 'the search goes on after closing'); au.hold = null; release(); await sleep(400); assert(au.calls.length === before, 'a closed drawer searched');
    await next(() => openAuditDrawer(), 'n=100', 'opening again');
    assert(!visible(el('auditFullBar')) && !el('auditFilter').value && !el('auditFrom').value && rows().length === 3, 'the drawer opens with the search of before');
  }
  au.recent = []; await next(reload, 'n=100', 'an empty record'); assert(el('auditTbody').textContent === '暂无记录' && visible(el('auditFullBtn')) && visible(el('auditFilter')), 'an empty record leaves no way to search');
  au.failure = 'boom'; await next(() => openAuditDrawer(), 'n=100', 'the first read fails'); assert(foot().includes('boom') && visible(el('auditFullBtn')) && !el('auditTbody').textContent.includes('加载中'), 'a first read that fails: ' + el('auditWrap').textContent); au.failure = null;

  // ---- 390 px: nothing sticks out, only the list scrolls ----
  au.answer = { ...found, total: 200, entries: Array.from({ length: 200 }, (_, i) => audited('2026-10-01 08:00:' + String(i % 60).padStart(2, '0'), '/api/nodes/n1/services/' + 'long-service-name-'.repeat(8) + i + '/restart')) };
  for (const [width, height] of [[390, 844], [768, 900], [1366, 900]]) {
    parent.resizeAuditFrame(width, height); await sleep(50); openAuditDrawer(); await tick(); el('auditFullBtn').click(); await tick();
    const drawer = el('auditDrawer').getBoundingClientRect(), body = el('auditDrawer').querySelector('.d-body'), bar = document.querySelector('#auditWrap .audit-toolbar');
    const inside = node => { const box = node.getBoundingClientRect(); return box.height > 0 && box.left >= drawer.left - 1 && box.right <= drawer.right + 1 && box.top >= drawer.top && box.bottom <= drawer.bottom + 1; };
    assert(innerWidth === width && rows().length === 200 && document.documentElement.scrollWidth <= width && body.scrollWidth <= body.clientWidth && bar.scrollWidth <= bar.clientWidth, width + 'px: something sticks out: ' + [document.documentElement.scrollWidth, body.scrollWidth, body.clientWidth, bar.scrollWidth, bar.clientWidth]);
    list().scrollTop = 3000;
    for (const node of [...bar.querySelectorAll('input, button'), el('auditFoot'), list(), list().querySelector('thead th')]) if (visible(node)) assert(inside(node), width + 'px: out of the drawer: ' + (node.id || node.textContent));
    assert(list().scrollTop === 3000 && body.scrollTop === 0 && list().clientHeight > 150, width + 'px: the list does not scroll on its own: ' + list().scrollTop + ' ' + list().clientHeight);
    if (width === 390) { setTime('auditFrom', '2026-10-01T00:00'); await tick(); assert(list().scrollTop === 0, 'another search does not start at its first row'); }
    closeDrawers();
  }

  // ---- clearing, from within the search ----
  if (admin) {
    openAuditDrawer(); await tick(); el('auditFullBtn').click(); await tick();
    await next(() => el('clearAuditBtn').click(), 'all=1', 'clearing'); assert(rows().length === 1 && rows()[0].textContent.includes('/api/audit/clear') && !el('clearAuditBtn').disabled && foot().includes('共匹配 1 条'), 'after clearing: ' + el('auditTbody').textContent);

    // A search under way, or waiting for a pause in typing, is given up at the click: the clearing here
    // takes longer than that pause. Afterwards the list is read once, also when clearing failed.
    for (const failure of [null, '文件正在使用']) for (const waiting of [false, true]) {
      const what = (waiting ? 'a search about to start' : 'a search under way') + (failure ? ', clearing fails' : '');
      au.answer = { ...found, total: 2 }; type(''); el('auditQueryBtn').click(); await tick(); assert(rows().length === 2, what + ': no list to begin with');
      let cleared; au.holdClear = new Promise(resolve => { cleared = resolve; }); au.clearFailure = failure; au.toasts = [];
      if (!waiting) au.hold = new Promise(resolve => { release = resolve; });
      const word = waiting ? '防抖' : '在途'; type(word); if (!waiting) { enter('auditFilter'); await tick(); assert(au.calls.at(-1).endsWith(encodeURIComponent(word)) && !au.signals.at(-1).aborted, what + ': not started'); }
      au.hold = null;
      await quiet(async () => {
        el('clearAuditBtn').click();
        assert(waiting || au.signals.at(-1).aborted, what + ': goes on while the record is cleared');
        await sleep(450); assert(el('clearAuditBtn').disabled, what + ': the clearing did not take its time');
      }, what);
      if (failure) au.answer = plenty;
      await next(cleared, 'all=1 q=' + word, what + ', afterwards'); au.holdClear = au.clearFailure = null;
      const shown = () => rows().length === 1 && rows()[0].textContent.includes(failure ? '执行终端命令' : '/api/audit/clear') && foot().includes('共匹配 1 条') && !el('clearAuditBtn').disabled;
      assert(shown() && au.toasts.length === 1 && au.toasts[0].includes(failure || '已清空'), what + ': ' + au.toasts + ' ' + el('auditWrap').textContent);
      if (!waiting) { release(); await tick(); assert(shown(), what + ': the search given up came through after all: ' + el('auditTbody').textContent); }
      await quiet(() => sleep(400), what + ', later');
    }
    au.clearFailure = '文件正在使用'; const listed = el('auditTbody').innerHTML;
    await quiet(() => el('clearAuditBtn').click(), 'clearing fails with nothing under way'); assert(el('auditTbody').innerHTML === listed && !el('clearAuditBtn').disabled, 'a failed clearing changed the list'); au.clearFailure = null;
  }
  assert(!window.injected, 'text was taken as markup');
  parent.auditDone('PASS');
})().catch(error => parent.auditDone('FAIL ' + role + ': ' + (error && error.stack || error)));
</script>`;
for (const [, script] of (html + setup + run).matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);

const shot = process.env.SCREENSHOT, width = Number(process.env.WIDTH) || 1366;
const show = `<script>(async () => {${open} openAuditDrawer(); await tick(); el('auditFullBtn').click(); await tick(); })();</script>`;
const inner = JSON.stringify(html.replace('<head>', '<head>' + setup).replace('</body>', (shot ? show : run) + '</body>')).replace(/</g, '\\u003c');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-audit-query-ui-'));
const file = path.join(dir, 'index.html');
// The super administrator first, then a manager, who sees no details.
fs.writeFileSync(file, `<!DOCTYPE html><html><body style="margin:0"><script>
const page = ${inner}, roles = ['admin', 'manager'];
let frame;
window.resizeAuditFrame = (width, height) => { frame.style.width = width + 'px'; frame.style.height = height + 'px'; };
const start = () => { window.auditRole = roles.shift(); if (frame) frame.remove(); frame = document.createElement('iframe'); frame.style.cssText = 'border:0;display:block'; resizeAuditFrame(${width}, 900); frame.srcdoc = page; document.body.appendChild(frame); };
window.auditDone = result => { if (result === 'PASS' && roles.length) { setTimeout(start, 0); return; } const out = document.createElement('pre'); out.id = 'result'; out.textContent = result; document.body.replaceChildren(out); };
start();
</script></body></html>`);
const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-sandbox', '--no-first-run', '--allow-file-access-from-files', '--window-size=' + Math.max(width, 500) + ',900', '--user-data-dir=' + path.join(dir, 'profile'), '--virtual-time-budget=60000', ...(shot ? ['--screenshot=' + path.resolve(shot)] : ['--dump-dom']), 'file://' + file], { stdio: ['ignore', 'pipe', 'ignore'] });
let out = '';
const timer = setTimeout(() => child.kill('SIGKILL'), 90000);
child.stdout.on('data', data => { out += data; });
child.on('exit', () => {
  clearTimeout(timer); fs.rmSync(dir, { recursive: true, force: true, maxRetries: 5 });
  if (shot) { console.log('saved ' + shot); return; }
  const result = (out.match(/<pre id="result">([\s\S]*?)<\/pre>/) || [])[1];
  if (result === 'PASS') console.log('PASS: latest 100 entries filtered in the page; search of everything by time and keyword, quick ranges, typing and input method, wrong times, no match, more than shown, details, late answers, failures, started or done, closing, narrow screens and clearing, which gives up a search under way.');
  else { console.error(result || 'no result\n' + out.slice(-1500)); process.exit(1); }
});
