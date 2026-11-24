// ---- 多机同名服务对比（只读：服务定义、JAR 文件与配置文件内容）----
// Uses only existing per-node APIs, so it works with every Agent version.
let compareState = null;
let compareTicket = 0;
const compareTextFile = /\.(ya?ml|properties|xml|conf|cfg|ini|json|txt|env|sh|bat|cmd|toml)$/i;

function compareCandidates(service) {
  return nodes.filter(n => (n.services || []).some(s => s.name === service));
}

function openCompare(service) {
  if (!service) return;
  const candidates = compareCandidates(service);
  const selected = new Set(candidates.filter(n => n.online).slice(0, 4).map(n => n.id));
  if (selId && candidates.some(n => n.id === selId)) selected.add(selId);
  compareState = { service, selected, results: null, file: '', fileResults: null, busy: false };
  document.getElementById('compareTitle').textContent = `多机对比 · ${service}`;
  openDrawer('compareDrawer');
  renderCompare();
  if ([...selected].filter(id => nodes.some(n => n.id === id && n.online)).length > 1) runCompare();
}

function toggleCompareNode(id, checked) {
  if (!compareState || compareState.busy) return;
  if (checked) compareState.selected.add(id); else compareState.selected.delete(id);
}

function renderCompare() {
  const body = document.getElementById('compareBody');
  if (!compareState || !body) return;
  const s = compareState, candidates = compareCandidates(s.service);
  let html = `<p class="d-note">选择部署了同名服务 <b>${esc(s.service)}</b> 的机器，对比服务定义、JAR 文件与配置文件。对比只读取数据，不修改任何机器。</p>
    <div class="compare-nodes">${candidates.map(n => `<label><input type="checkbox" ${s.selected.has(n.id) ? 'checked' : ''} ${n.online ? '' : 'disabled'} onchange="toggleCompareNode(${jsArg(n.id)}, this.checked)"> ${esc(n.label || n.name)}${n.online ? '' : '（离线）'}</label>`).join('')}</div>
    <div class="responsive-toolbar"><button type="button" class="primary" ${s.busy ? 'disabled' : ''} onclick="runCompare()">${s.busy ? '对比中…' : s.results ? '重新对比' : '开始对比'}</button></div>`;
  if (s.results) html += compareResultHtml(s);
  body.innerHTML = html;
}

async function runCompare() {
  const s = compareState;
  if (!s || s.busy) return;
  const ids = [...s.selected].filter(id => nodes.some(n => n.id === id && n.online));
  if (ids.length < 2) { toast('请至少选择两台在线机器', true); return; }
  const ticket = ++compareTicket;
  s.busy = true; s.file = ''; s.fileResults = null; renderCompare();
  const name = encodeURIComponent(s.service);
  const results = await Promise.all(ids.map(async id => {
    const base = `/api/nodes/${encodeURIComponent(id)}/services/${name}`;
    const node = nodes.find(n => n.id === id);
    try {
      const [spec, list] = await Promise.all([api('GET', base), api('GET', `${base}/files?tree=1`).catch(() => null)]);
      return { id, label: node ? node.label || node.name : id, base, spec: spec?.spec || {}, files: Array.isArray(list?.files) ? list.files : [] };
    } catch (e) { return { id, label: node ? node.label || node.name : id, base, error: e.message }; }
  }));
  if (ticket !== compareTicket || compareState !== s) return;
  s.results = results; s.busy = false;
  renderCompare();
}

// Flatten a service spec into comparable display rows.
function compareSpecRows(spec) {
  const rows = new Map();
  const put = (key, value) => rows.set(key, value == null || value === '' ? '' : Array.isArray(value) ? value.join(' ') : typeof value === 'object' ? JSON.stringify(value) : String(value));
  put('JAR 路径', spec.jar); put('启动命令', spec.exec); put('JDK', spec.java_home); put('JVM 参数', spec.jvm_opts); put('程序参数', spec.args);
  put('工作目录', spec.workdir); put('开机自启', spec.auto_start ? '是' : '否'); put('启动依赖', spec.depends_on); put('每日定时重启', spec.daily_restart);
  put('崩溃自动拉起', spec.restart?.enabled ? '是' : '否'); put('健康检查', spec.health_check ? `${spec.health_check.type} ${spec.health_check.target}` : '');
  put('前端目录', spec.web_dirs);
  Object.keys(spec.env || {}).sort().forEach(key => put('环境变量 ' + key, spec.env[key]));
  return rows;
}

function compareJarRow(result) {
  const jar = baseName(result.spec.jar || '');
  const file = jar && result.files.find(f => baseName(f.name) === jar);
  return file ? `${fmtSize(file.size)} · ${file.mod_time || ''}` : jar ? '未找到文件' : '';
}

function compareResultHtml(s) {
  const ok = s.results.filter(r => !r.error);
  let html = s.results.filter(r => r.error).map(r => `<div class="err-text">${esc(r.label)}：${esc(r.error)}</div>`).join('');
  if (ok.length < 2) return html + '<div class="d-note">可对比的机器不足两台。</div>';
  const rowSets = ok.map(r => compareSpecRows(r.spec));
  const keys = [...new Set(rowSets.flatMap(rows => [...rows.keys()]))];
  const rows = [['JAR 文件（大小 · 修改时间）', ok.map(compareJarRow)], ...keys.map(key => [key, rowSets.map(rows => rows.get(key) || '')])];
  const differing = rows.filter(([, values]) => new Set(values).size > 1).length;
  html += `<h3>服务定义 <span class="d-note">${differing ? `${differing} 项不一致（已标出）` : '全部一致'}</span></h3>
    <div class="table-scroll"><table class="compare-table"><thead><tr><th>项目</th>${ok.map(r => `<th>${esc(r.label)}</th>`).join('')}</tr></thead><tbody>
    ${rows.filter(([, values]) => values.some(Boolean)).map(([key, values]) => {
      const diff = new Set(values).size > 1;
      return `<tr class="${diff ? 'diff' : ''}"><td>${diff ? '<span class="tag backoff">不同</span> ' : ''}${esc(key)}</td>${values.map(v => `<td>${esc(v) || '<span class="d-note">（未设置）</span>'}</td>`).join('')}</tr>`;
    }).join('')}</tbody></table></div>`;
  const names = [...new Set(ok.flatMap(r => r.files.filter(f => !f.is_dir && compareTextFile.test(f.name)).map(f => f.name)))].sort();
  html += `<h3>配置文件内容</h3>`;
  if (!names.length) return html + '<div class="d-note">服务 JAR 所在目录没有可对比的文本配置文件。</div>';
  html += `<div class="responsive-toolbar"><select id="compareFileSel">${names.map(name => `<option value="${esc(name)}" ${name === s.file ? 'selected' : ''}>${esc(name)}</option>`).join('')}</select>
    <button type="button" onclick="compareFile(document.getElementById('compareFileSel').value)">对比此文件</button>
    <span class="d-note">以第一台机器（${esc(ok[0].label)}）为基准</span></div>`;
  if (s.fileResults) html += compareFileHtml(s.fileResults);
  return html;
}

async function compareFile(name) {
  const s = compareState;
  if (!s || !s.results || !name) return;
  const ticket = ++compareTicket;
  s.file = name; s.fileResults = null;
  const ok = s.results.filter(r => !r.error);
  const fileResults = await Promise.all(ok.map(async r => {
    if (!r.files.some(f => f.name === name)) return { label: r.label, missing: true };
    try { const d = await api('POST', `${r.base}/files/read`, { path: name }); return { label: r.label, content: d?.content || '' }; }
    catch (e) { return { label: r.label, error: e.message }; }
  }));
  if (ticket !== compareTicket || compareState !== s) return;
  s.fileResults = fileResults;
  renderCompare();
}

function compareFileHtml(results) {
  const base = results[0];
  if (base.missing || base.error) return `<div class="err-text">基准机器 ${esc(base.label)} ${base.missing ? '没有此文件' : '读取失败：' + esc(base.error)}</div>`;
  return results.slice(1).map(r => {
    if (r.missing) return `<h4>${esc(r.label)}</h4><div class="d-note">该机器没有此文件。</div>`;
    if (r.error) return `<h4>${esc(r.label)}</h4><div class="err-text">读取失败：${esc(r.error)}</div>`;
    const diff = lineDiff(base.content, r.content);
    const changed = diff.filter(d => d.op !== ' ').length;
    return `<h4>${esc(base.label)} → ${esc(r.label)} <span class="d-note">${diff.tooLarge ? '文件过大，仅显示是否相同' : changed ? `${changed} 行不同` : '内容相同'}</span></h4>
      ${diff.tooLarge ? `<div class="d-note">${base.content === r.content ? '内容相同' : '内容不同'}</div>` : changed ? `<pre class="diff-view">${diffHunks(diff).map(d => d.op === '…' ? '<span class="diff-gap">…</span>' : `<span class="diff-${d.op === '+' ? 'add' : d.op === '-' ? 'del' : 'ctx'}">${d.op} ${esc(d.line)}</span>`).join('\n')}</pre>` : ''}`;
  }).join('');
}

// Line diff by longest common subsequence; bounded to keep the browser responsive.
function lineDiff(a, b) {
  const x = a.replace(/\r\n/g, '\n').split('\n'), y = b.replace(/\r\n/g, '\n').split('\n');
  if (x.length * y.length > 4e6) { const out = []; out.tooLarge = true; return out; }
  const n = x.length, m = y.length, dp = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1));
  for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--) dp[i][j] = x[i] === y[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
  const out = [];
  let i = 0, j = 0;
  while (i < n && j < m) {
    if (x[i] === y[j]) { out.push({ op: ' ', line: x[i] }); i++; j++; }
    else if (dp[i + 1][j] >= dp[i][j + 1]) out.push({ op: '-', line: x[i++] });
    else out.push({ op: '+', line: y[j++] });
  }
  while (i < n) out.push({ op: '-', line: x[i++] });
  while (j < m) out.push({ op: '+', line: y[j++] });
  return out;
}

// Keep three lines of context around each change.
function diffHunks(diff) {
  const keep = diff.map(() => false);
  diff.forEach((d, i) => { if (d.op !== ' ') for (let k = Math.max(0, i - 3); k <= Math.min(diff.length - 1, i + 3); k++) keep[k] = true; });
  const out = [];
  diff.forEach((d, i) => { if (keep[i]) out.push(d); else if (out.length && out[out.length - 1].op !== '…') out.push({ op: '…' }); });
  return out;
}
