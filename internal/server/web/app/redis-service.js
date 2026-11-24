// ---- Redis 服务：修改页与编辑配置 ----
// 达梦新云 CDM 使用同样的“指令 值”配置，服务类型也是 redis，共用这里的页面。
// 读取配置文件会记入审计，所以只在打开抽屉、保存后和手动刷新时读取，定时刷新沿用已读内容。
const redisPages = new Map();
let redisEdit = null;

const redisPolicies = ['noeviction', 'allkeys-lru', 'allkeys-lfu', 'allkeys-random', 'volatile-lru', 'volatile-lfu', 'volatile-random', 'volatile-ttl'];

// Splits one configuration line the way Redis does; null means broken quoting.
function redisConfArgs(line) {
  const args = [];
  for (let i = 0; i < line.length;) {
    if (/\s/.test(line[i])) { i++; continue; }
    let text = '', quote = '';
    for (; i < line.length; i++) {
      const c = line[i];
      if (quote === '"') {
        if (c === '\\' && /^x[0-9a-f]{2}$/i.test(line.slice(i + 1, i + 4))) { text += String.fromCharCode(parseInt(line.slice(i + 2, i + 4), 16)); i += 3; }
        else if (c === '\\' && i + 1 < line.length) { i++; text += { n: '\n', r: '\r', t: '\t', b: '\b', a: '\x07' }[line[i]] ?? line[i]; }
        else if (c === '"') { if (i + 1 < line.length && !/\s/.test(line[i + 1])) return null; quote = 'done'; i++; break; }
        else text += c;
      } else if (quote === "'") {
        if (c === '\\' && line[i + 1] === "'") { text += "'"; i++; }
        else if (c === "'") { if (i + 1 < line.length && !/\s/.test(line[i + 1])) return null; quote = 'done'; i++; break; }
        else text += c;
      } else if (/\s/.test(c)) break;
      else if (c === '"' || c === "'") quote = c;
      else text += c;
    }
    if (quote === '"' || quote === "'") return null;
    args.push(text);
  }
  return args;
}

function parseRedisConf(content) {
  const lines = String(content).split('\n'), active = [];
  lines.forEach((raw, index) => {
    const line = raw.trim();
    if (!line || line[0] === '#') return;
    const args = redisConfArgs(line);
    if (args && args.length) active.push({ index, name: args[0].toLowerCase(), args: args.slice(1) });
  });
  return { lines, active };
}

// The last occurrence wins, as in Redis; undefined means the directive is not set.
function redisConfValue(conf, name) {
  const found = conf.active.filter(item => item.name === name).pop();
  return found ? found.args.join(' ') : undefined;
}

// Save rules accumulate over lines; an empty rule clears the ones before it.
function redisConfSave(conf) {
  const items = conf.active.filter(item => item.name === 'save');
  if (!items.length) return undefined;
  let rules = [];
  for (const item of items) {
    if (item.args.length === 1 && item.args[0] === '') rules = [];
    else for (let i = 0; i + 1 < item.args.length; i += 2) rules.push(item.args[i] + ' ' + item.args[i + 1]);
  }
  return rules.length ? rules.join('; ') : 'off';
}

// changes: directive -> lines to keep for it ([] removes it). Comments, other
// directives and the line endings of the file stay as they are.
function changeRedisConf(content, changes) {
  const conf = parseRedisConf(content), eol = /\r\n/.test(content) ? '\r\n' : '\n';
  const lines = conf.lines.map(line => [line.replace(/\r$/, '')]);
  const append = [];
  for (const [name, values] of Object.entries(changes)) {
    const at = conf.active.filter(item => item.name === name).map(item => item.index);
    const text = values.map(value => name + ' ' + value);
    for (const index of at) lines[index] = [];
    if (at.length) lines[at[at.length - 1]] = text;
    else append.push(...text);
  }
  const out = lines.flat();
  if (append.length) {
    if (out[out.length - 1] === '') out.pop();
    out.push(...append, '');
  }
  return out.join(eol);
}

function redisProduct(spec) {
  return /(^|[\\/])cdm_server$/i.test((spec && spec.exec || [])[0] || '') ? '达梦新云 CDM' : 'Redis';
}

// Directives given on the command line ("--port 7000") override the file.
function redisOverrides(spec) {
  const exec = spec.exec || [], overrides = {};
  let name = '';
  for (const arg of exec.slice(1)) {
    if (/^--[a-z]/i.test(arg)) { name = arg.slice(2).toLowerCase(); overrides[name] = ''; }
    else if (name) overrides[name] = (overrides[name] + ' ' + arg).trim();
  }
  return overrides;
}

// Path for the service file API: relative inside the work directory, so it is
// the same entry as in the file tree; absolute otherwise.
function redisConfigPath(spec, windows) {
  const path = (spec.exec || [])[1] || '';
  if (!path || path.startsWith('-')) return '';
  const normal = value => windows ? value.replace(/\\/g, '/') : value;
  const base = normal(spec.workdir || '').replace(/\/+$/, '') + '/', file = normal(path);
  const same = windows ? file.slice(0, base.length).toLowerCase() === base.toLowerCase() : file.startsWith(base);
  return base.length > 1 && same ? file.slice(base.length) : path;
}

function redisCommandText(spec) {
  const out = [];
  let hide = false;
  for (const arg of spec.exec || []) {
    if (/^--/.test(arg)) { out.push(arg); hide = /^--(requirepass|masterauth|user)$/i.test(arg); }
    else out.push(hide ? '******' : arg);
  }
  return out.join(' ');
}

function redisLoopback(bind) {
  const hosts = String(bind || '').split(/\s+/).map(host => host.replace(/^-/, '')).filter(Boolean);
  return hosts.length > 0 && hosts.every(host => host === '::1' || host === 'localhost' || /^127\./.test(host));
}

function redisProbeHost(bind) {
  const hosts = String(bind || '').split(/\s+/).map(host => host.replace(/^-/, '')).filter(Boolean);
  const wild = host => host === '*' || host === '0.0.0.0' || host === '::' || host === '::*';
  return !hosts.length || hosts.some(wild) || hosts.some(host => /^127\./.test(host)) ? '127.0.0.1' : hosts.find(host => /^\d+\./.test(host)) || '127.0.0.1';
}

// Values in effect: the command line first, then the file.
function redisSettings(page) {
  const conf = page.content == null ? null : parseRedisConf(page.content), overrides = redisOverrides(page.spec);
  const get = name => overrides[name] !== undefined ? overrides[name] : conf ? redisConfValue(conf, name) : undefined;
  return { conf, overrides, get, save: overrides.save !== undefined ? overrides.save : conf ? redisConfSave(conf) : undefined };
}

async function loadRedisUpdData(nodeId, service, base, ticket) {
  const target = { node: nodeId, service, base, key: JSON.stringify([nodeId, service]) };
  const current = () => ticket === updLoadTicket && selId === nodeId && updNodeId === nodeId && updSvc === service;
  const read = (method, url, body) => api(method, url, body).then(data => ({ data: data || {}, error: null })).catch(e => ({ data: {}, error: e.message }));
  const [detail, files] = await Promise.all([read('GET', base), read('GET', `${base}/files?tree=1`)]);
  if (!current()) return;
  const node = nodes.find(n => n.id === nodeId) || {}, spec = detail.data.spec || null;
  const path = spec ? redisConfigPath(spec, node.os === 'windows') : '';
  let page = redisPages.get(target.key);
  if (!page || page.path !== path || !spec) page = { path, content: null, error: null, read: false };
  page.spec = spec; page.specError = detail.error;
  if (path && !page.read) {
    const conf = await read('POST', `${base}/files/read`, { path, scope: '' });
    if (!current()) return;
    page.read = true; page.error = conf.error; page.content = conf.error ? null : String(conf.data.content ?? '');
  }
  redisPages.set(target.key, page);
  updFileErr = files.error; updFiles = files.data.files || [];
  acceptServiceFileTree(target, files.data, files.error);
  renderUpd();
  const tree = currentServiceFileTarget();
  if (tree) refreshExpandedServiceTree(tree);
}

function forgetRedisPage(nodeId, service) { redisPages.delete(JSON.stringify([nodeId, service])); }
function reloadUpdDrawer() { if (!editingSpec) forgetRedisPage(updNodeId, updSvc); return loadUpdData(); }
// The raw file editor saved this content; show it without another audited read.
function redisConfigSaved(target, path, content) {
  const page = redisPages.get(JSON.stringify([target.node, target.service]));
  if (page && page.path === path) { page.content = content; page.error = null; }
}

function redisSummaryHtml(svc, node, page) {
  const spec = page.spec, set = redisSettings(page), unread = !!page.path && page.content == null;
  const unknown = unread ? '未读取到' : '未设置';
  const bind = set.get('bind'), port = set.get('port'), host = redisProbeHost(bind), password = set.get('requirepass'), local = redisLoopback(bind);
  const shown = port === undefined ? '' : (local ? '127.0.0.1' : host === '127.0.0.1' ? node.ip || '机器 IP' : host) + ':' + port;
  const rows = [
    ['产品', esc(redisProduct(spec))],
    ['状态', `<span class="tag ${esc(svc.state || '')}" title="${esc(svc.last_error || '')}">${esc(serviceStateName(svc.state))}</span>${svc.pid ? ' PID ' + esc(String(svc.pid)) + ' · 运行 ' + esc(fmtUptime(svc.uptime_sec)) : ''}`],
    ...(svc.last_error && svc.state !== 'running' ? [['失败原因', `<span class="redis-warn">${esc(svc.last_error)}</span>`]] : []),
    ['连接地址', shown ? `${esc(shown)} <span class="redis-hint">${local ? '仅本机可连接' : '允许其它机器连接，请同时检查防火墙'}</span>` : esc(unknown)],
    ['访问密码', password ? '已设置' : unread ? '未读取到' : `<span class="${local ? '' : 'redis-warn'}">未设置${local ? '' : '，建议设置密码'}</span>`],
    ['内存', `${svc.mem_rss ? '已用 ' + esc(fmtSize(svc.mem_rss)) + ' · ' : ''}上限 ${esc(unread ? '未读取到' : /[1-9]/.test(set.get('maxmemory') || '') ? set.get('maxmemory') : '不限')} · 写满时 ${esc(set.get('maxmemory-policy') || (unread ? '未读取到' : 'noeviction（默认）'))}`],
    ['持久化', esc(unread ? '未读取到' : `AOF ${set.get('appendonly') === 'yes' ? '开启（' + (set.get('appendfsync') || 'everysec') + '）' : '关闭'} · RDB ${set.save === 'off' ? '关闭' : set.save || '默认规则'}`)],
    ['数据目录', esc(set.get('dir') || (unread ? '未读取到' : '未设置，使用工作目录'))],
    ['配置文件', esc(page.path ? (spec.exec || [])[1] : '无，参数由启动命令指定')],
    ['启动命令', esc(redisCommandText(spec))],
  ];
  const background = set.get('daemonize') === 'yes' ? '<div class="d-note redis-warn">配置中的 daemonize yes 会让进程转入后台，Agent 会当成已退出而反复重启，请改为 no。</div>' : '';
  return `${background}<div class="redis-kv">${rows.map(([k, value]) => `<span>${k}</span><div>${value}</div>`).join('')}</div>`;
}

function renderRedisUpd(svc, node) {
  const target = currentServiceFileTarget(), page = target && redisPages.get(target.key), body = document.getElementById('updBody');
  if (!page) { body.innerHTML = '<div class="empty">加载中…</div>'; return; }
  const product = page.spec ? redisProduct(page.spec) : 'Redis';
  const file = baseName(page.path || 'redis.conf');
  const overview = `<section class="form-sec"><h3>${esc(product)}</h3>
    ${page.spec ? `<div class="responsive-toolbar" style="margin-bottom:10px">
      <button class="primary" onclick="editSpec()">编辑配置</button>
      ${page.path ? `<button onclick="editCfg(${jsArg(page.path)},'')">编辑 ${esc(file)}</button>` : ''}</div>
      ${page.error ? `<div class="d-note redis-warn">读取配置文件失败：${esc(page.error)}</div>` : ''}
      ${redisSummaryHtml(svc, node, page)}` : `<div class="d-note redis-warn">读取服务定义失败：${esc(page.specError || '未知错误')}</div>`}<div style="height:10px"></div></section>`;
  const files = `<div class="responsive-toolbar" style="margin-bottom:8px"><button onclick="pickFiles()">上传文件</button>
      ${canServiceOperate() && node.file_manage ? `<button type="button" onclick="createServiceFolder('', currentServiceFileTarget())">新建文件夹</button>` : ''}
      <span class="d-note" style="display:inline;margin:0">数据存放在概览里的数据目录，不在这里；同名旧文件自动存 .bak</span></div>
    ${updFileErr ? agentTooOld(updFileErr) : `<div id="serviceFileTreeBody">${serviceFileTreeHtml(target)}</div>`}`;
  body.innerHTML = updTabsHtml(svc, node, { overview, files });
}

function redisField(page, set, name, label, html) {
  const locked = set.overrides[name] !== undefined;
  return `<div><label>${label}${locked ? '（由启动命令 --' + esc(name) + ' 指定，这里不能改）' : ''}</label>${html(locked ? 'disabled' : '')}</div>`;
}

function redisSelect(id, value, options, attrs) {
  const list = value !== undefined && !options.some(([key]) => key === value) ? [...options, [value, value]] : options;
  return `<select id="${id}" ${attrs}>${list.map(([key, label]) => `<option value="${esc(key)}" ${key === (value ?? '') ? 'selected' : ''}>${esc(label)}</option>`).join('')}</select>`;
}

function redisParamsHtml(page, set) {
  if (!page.path) return '<div class="d-note">此服务没有配置文件，参数由启动命令指定。需要修改时，请在目标机器 services 目录的 yaml 中调整启动命令。</div>';
  if (page.content == null) return `<div class="d-note redis-warn">读取配置文件失败：${esc(page.error || '未知错误')}。下面只能修改运行与监管设置。</div>`;
  const text = (name, label, id, hint, type = 'text') => redisField(page, set, name, label, attrs => `<input id="${id}" type="${type}" value="${esc(set.get(name) ?? '')}" placeholder="${esc(hint)}" ${attrs}>`);
  const includes = set.conf.active.some(item => item.name === 'include');
  return `${includes ? '<div class="d-note redis-warn">配置里有 include，被包含文件中的同名参数可能覆盖这里的值。</div>' : ''}
    <div class="form-grid redis-form">
      ${text('bind', '监听地址（多个用空格分隔）', 'r_bind', '未设置')}
      ${text('port', '端口', 'r_port', '默认 6379', 'number')}
      ${redisField(page, set, 'requirepass', set.get('requirepass') ? '访问密码（已设置，留空不修改）' : '访问密码（未设置）', attrs => `<input id="r_pass" type="password" autocomplete="new-password" placeholder="至少 8 位字母、数字、. _ -" ${attrs}>`)}
      ${text('maxclients', '最大连接数', 'r_maxclients', '默认 10000', 'number')}
      ${text('maxmemory', '内存上限（如 512mb、2gb；留空或 0 不限）', 'r_maxmemory', '不限')}
      ${redisField(page, set, 'maxmemory-policy', '内存写满时', attrs => redisSelect('r_policy', set.get('maxmemory-policy'), [['', '默认（noeviction，拒绝写入）'], ...redisPolicies.map(p => [p, p])], attrs))}
      ${redisField(page, set, 'appendonly', 'AOF 持久化', attrs => redisSelect('r_aof', set.get('appendonly'), [['', '默认（关闭）'], ['yes', '开启'], ['no', '关闭']], attrs))}
      ${redisField(page, set, 'appendfsync', 'AOF 刷盘', attrs => redisSelect('r_fsync', set.get('appendfsync'), [['', '默认（everysec）'], ['everysec', '每秒（everysec）'], ['always', '每次写入（always）'], ['no', '由系统决定（no）']], attrs))}
      ${redisField(page, set, 'save', 'RDB 快照（秒 写入次数；off 关闭）', attrs => `<input id="r_save" value="${esc(set.save ?? '')}" placeholder="3600 1; 300 100; 60 10000" ${attrs}>`)}
      ${text('timeout', '空闲连接断开（秒，0 不断开）', 'r_timeout', '默认 0', 'number')}
    </div>
    <div class="d-note">RDB 快照多条用分号隔开，留空用默认规则。只改写有变动的参数，其它内容和注释保留，旧文件存为 .bak。改密码后，应用和“数据库连接”里的密码要同步修改。数据目录等其它参数请用“编辑 ${esc(baseName(page.path))}”。</div>`;
}

function editRedisSpec(s) {
  const target = currentServiceFileTarget(), node = nodes.find(n => n.id === selId) || {}, known = redisPages.get(target.key);
  const path = redisConfigPath(s, node.os === 'windows');
  const page = known && known.path === path ? known : { path, content: null, error: '请返回后点右上角“刷新”', read: false };
  page.spec = s;
  const set = redisSettings(page);
  redisEdit = { target, page, set, content: page.content, busy: false, check: s.health_check && s.health_check.target || '' };
  document.getElementById('updBody').innerHTML = `
    <h3 class="d-sec">编辑配置 · ${esc(s.name)}</h3>
    <section class="form-sec"><h3>${esc(redisProduct(s))} 参数</h3>
    ${redisParamsHtml(page, set)}</section>
    <section class="form-sec"><h3>运行与监管</h3>
    <div class="form-grid redis-form">
      <div class="f-wide"><label for="e_label">中文名称 / 备注</label><input id="e_label" value="${esc(s.label || '')}"></div>
      ${specSuperviseHtml(s, false, '健康检查（改端口时自动跟随）')}
    </div></section>
    <details class="form-sec"><summary>高级<small>工作目录与启动命令</small></summary>
      <div class="form-grid">
        <div class="f-wide"><label for="e_workdir">工作目录</label><input id="e_workdir" value="${esc(s.workdir || '')}"><div class="f-hint">程序文件树的根目录，一般不用改</div></div>
        <div class="f-wide"><label>启动命令</label><input value="${esc(redisCommandText(s))}" readonly><div class="f-hint">只读；在目标机器 services 目录的 yaml 中修改</div></div>
      </div></details>
    <div class="form-actions"><span class="d-foot-note">保存后在下次启动或重启时生效</span><button onclick="editingSpec=false;renderUpd()">返回</button>${roleActionAllowed('service.control') ? '<button class="redis-save" onclick="saveSpec(true)">保存并重启</button>' : ''}<button class="primary redis-save" onclick="saveSpec()">保存</button></div>`;
}

// Returns the changed directives, or null after reporting an invalid value.
function collectRedisChanges(edit) {
  const { set } = edit, changes = {};
  if (edit.content == null) return changes;
  const fail = message => { toast(message, true); return null; };
  const field = (id, name) => {
    const input = document.getElementById(id);
    if (!input || input.disabled) return null;
    const value = input.value.trim(), old = (set.get(name) ?? '').trim();
    return value === old ? null : value;
  };
  const scalar = (id, name, valid, message) => {
    const value = field(id, name);
    if (value === null) return true;
    if (value !== '' && !valid(value)) { fail(message); return false; }
    changes[name] = value === '' ? [] : [value];
    return true;
  };
  const integer = (min, max) => value => /^\d+$/.test(value) && Number(value) >= min && Number(value) <= max;
  if (!scalar('r_bind', 'bind', value => value.split(/\s+/).every(host => /^-?(\*|localhost|[0-9a-f.:]+|::\*)$/i.test(host)), '监听地址只能填 IP，多个用空格分隔')) return null;
  if (!scalar('r_port', 'port', integer(1, 65535), '端口必须是 1–65535')) return null;
  if (!scalar('r_maxclients', 'maxclients', integer(1, 1000000), '最大连接数必须是正整数')) return null;
  if (!scalar('r_maxmemory', 'maxmemory', value => /^\d+(b|k|kb|m|mb|g|gb)?$/i.test(value), '内存上限格式如 512mb、2gb')) return null;
  if (!scalar('r_timeout', 'timeout', integer(0, 2147483647), '空闲断开时间必须是不小于 0 的整数')) return null;
  for (const [id, name] of [['r_policy', 'maxmemory-policy'], ['r_aof', 'appendonly'], ['r_fsync', 'appendfsync']]) scalar(id, name, () => true, '');
  const pass = document.getElementById('r_pass');
  if (pass && !pass.disabled && pass.value) {
    if (!/^[A-Za-z0-9._-]{8,128}$/.test(pass.value)) return fail('访问密码须为 8–128 位字母、数字、点、横线或下划线');
    changes.requirepass = [pass.value];
  }
  const save = document.getElementById('r_save');
  if (save && !save.disabled && save.value.trim() !== (set.save ?? '')) {
    const value = save.value.trim();
    if (value === '') changes.save = [];
    else if (/^off$/i.test(value)) changes.save = ['""'];
    else {
      const rules = value.split(/[;；\n]+/).map(rule => rule.trim().replace(/\s+/g, ' ')).filter(Boolean);
      if (!rules.every(rule => /^[1-9]\d* \d+$/.test(rule))) return fail('RDB 快照格式为“秒 写入次数”，如 3600 1; 300 100');
      changes.save = rules;
    }
  }
  return changes;
}

function redisChangesConfirmed(edit, changes) {
  const { set } = edit, next = name => changes[name] ? changes[name][0] : set.get(name);
  if (changes.appendonly && next('appendonly') === 'yes' && set.get('appendonly') !== 'yes' &&
    !confirm('开启 AOF 前请注意：改配置后直接重启，只会从 AOF 加载，现有 RDB 里的数据不会载入。\n\n已有数据时，请先在数据库控制台执行：\nCONFIG SET appendonly yes\n等 INFO persistence 中 aof_rewrite_in_progress 变为 0，再保存这里。\n\n确认是全新实例，或已完成上述步骤？')) return false;
  if ((changes.bind || changes.port) && !redisLoopback(next('bind')) && !next('requirepass') &&
    !confirm('当前没有访问密码，且监听地址允许其它机器连接。\n确认继续？')) return false;
  return true;
}

function redisEditIsCurrent(edit) {
  return !!edit && edit === redisEdit && editingSpec && edit.target.node === selId && edit.target.node === updNodeId && edit.target.service === updSvc &&
    document.getElementById('updDrawer').classList.contains('open');
}

async function saveRedisSpec(restart) {
  const edit = redisEdit;
  if (!redisEditIsCurrent(edit)) { toast('目标已变化，请重新打开服务。', true); return; }
  if (edit.busy) return;
  const s = JSON.parse(JSON.stringify(specCache));
  s.label = v('e_label') || undefined;
  s.workdir = v('e_workdir') || undefined;
  const changes = collectRedisChanges(edit);
  if (!changes) return;
  const changed = Object.keys(changes).length > 0;
  if ((changes.bind || changes.port) && v('e_check') === edit.check && edit.check) {
    const bind = edit.set.get('bind'), port = edit.set.get('port') ?? '6379';
    if ([port, '127.0.0.1:' + port, redisProbeHost(bind) + ':' + port].includes(edit.check)) {
      const value = name => changes[name] ? changes[name][0] : edit.set.get(name);
      document.getElementById('e_check').value = redisProbeHost(value('bind')) + ':' + (value('port') ?? '6379');
    }
  }
  if (!applySpecSupervise(s)) return;
  if (!redisChangesConfirmed(edit, changes)) return;
  const { base } = edit.target, { page } = edit;
  const buttons = () => document.querySelectorAll('#updBody .redis-save');
  edit.busy = true; buttons().forEach(button => { button.disabled = true; });
  let wrote = false;
  try {
    if (changed) {
      const now = await api('POST', `${base}/files/read`, { path: page.path, scope: '' });
      if (String(now && now.content) !== edit.content) throw new Error('配置文件在打开后被改过，请返回并点右上角“刷新”后再编辑');
      const content = changeRedisConf(edit.content, changes);
      await api('POST', `${base}/files/write`, { path: page.path, content, scope: '' });
      wrote = true; edit.content = page.content = content; page.error = null;
    }
    await api('PUT', base, s);
  } catch (e) {
    toast((wrote ? '配置文件已保存，但运行设置保存失败：' : '保存失败：') + e.message, true);
    edit.busy = false; buttons().forEach(button => { button.disabled = false; });
    if (wrote && redisEditIsCurrent(edit)) edit.set = redisSettings(page);
    return;
  }
  edit.busy = false;
  const current = redisEditIsCurrent(edit);
  if (current) editingSpec = false;
  toast('配置已保存，重启服务后生效');
  if (restart) await doAct(edit.target.service, 'restart', true, edit.target.node);
  else refresh();
  if (current) loadUpdData();
}
