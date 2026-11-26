// ---- 容器服务：部署、修改、换镜像 ----
// 端口、挂载、环境变量按 docker run 的写法逐行填写，校验以 Agent 为准。

// ---- 命令行文本 ----
// Splits a command line the way a shell does; null means a quote is not closed.
function splitShellWords(text) {
  const words = [];
  let word = '', open = false, quote = '';
  const source = String(text || '').replace(/\\\r?\n/g, ' ');
  for (let i = 0; i < source.length; i++) {
    const c = source[i];
    if (quote) {
      if (c === quote) quote = '';
      else if (c === '\\' && quote === '"' && /["\\$`]/.test(source[i + 1] || '')) word += source[++i];
      else word += c;
    } else if (c === '"' || c === "'") { quote = c; open = true; }
    else if (c === '\\' && i + 1 < source.length) { word += source[++i]; open = true; }
    else if (/\s/.test(c)) { if (open) { words.push(word); word = ''; open = false; } }
    else { word += c; open = true; }
  }
  if (quote) return null;
  if (open) words.push(word);
  return words;
}
function joinShellWords(words) {
  return (words || []).map(word => /^[A-Za-z0-9_@%+=:,./-]+$/.test(word) ? word : "'" + String(word).replace(/'/g, "'\\''") + "'").join(' ');
}

// Keep in step with internal/spec/container.go.
const containerSwitches = new Set(['init', 'privileged', 'read-only', 'tty', 'interactive', 'oom-kill-disable', 'publish-all', 'no-healthcheck', 'disable-content-trust', 'no-hosts', 'replace', 'rootfs', 'tls-verify', 'rm', 'detach', 'sig-proxy', 'quiet', 'help']);
const containerShortOptions = { a: 'attach', c: 'cpu-shares', d: 'detach', e: 'env', h: 'hostname', i: 'interactive', l: 'label', m: 'memory', p: 'publish', P: 'publish-all', t: 'tty', u: 'user', v: 'volume', w: 'workdir' };

// Reads options up to the first word that is none. Returns [[name, value|null]], the rest, or an error.
function parseContainerOptions(words) {
  const options = [];
  let i = 0;
  for (; i < words.length && words[i].startsWith('-') && words[i] !== '-'; i++) {
    const word = words[i];
    if (word === '--') { i++; break; }
    if (word.startsWith('--')) {
      const cut = word.indexOf('='), name = cut < 0 ? word.slice(2) : word.slice(2, cut);
      if (cut >= 0) options.push([name, word.slice(cut + 1)]);
      else if (containerSwitches.has(name)) options.push([name, null]);
      else if (i + 1 >= words.length) return { error: '参数 --' + name + ' 缺少值' };
      else options.push([name, words[++i]]);
      continue;
    }
    for (let j = 1; j < word.length; j++) {
      const name = containerShortOptions[word[j]];
      if (!name) return { error: '不认识的参数 ' + word };
      if (containerSwitches.has(name)) { options.push([name, null]); continue; }
      const rest = word.slice(j + 1).replace(/^=/, '');
      if (rest) options.push([name, rest]);
      else if (i + 1 >= words.length) return { error: '参数 -' + word[j] + ' 缺少值' };
      else options.push([name, words[++i]]);
      break;
    }
  }
  return { options, rest: words.slice(i) };
}

// Turns a "docker run" command into the fields of the form.
function parseDockerRun(text) {
  const words = splitShellWords(text);
  if (!words) return { error: '命令里有没有成对的引号' };
  while (words.length && /^(sudo|docker|podman|container|run|create)$/.test(words[0])) words.shift();
  const parsed = parseContainerOptions(words);
  if (parsed.error) return parsed;
  if (!parsed.rest.length) return { error: '没有找到镜像名，请粘贴完整的 docker run 命令' };
  const out = { image: parsed.rest[0], command: parsed.rest.slice(1), name: '', ports: [], mounts: [], env: [], network: '', memory: '', cpus: '', entrypoint: '', options: [], restart: null, stop: '', notes: [] };
  for (const [name, value] of parsed.options) {
    switch (name) {
      case 'name': out.name = value; break;
      case 'publish': out.ports.push(value); break;
      case 'volume': out.mounts.push(value); break;
      case 'env': if (value.includes('=')) out.env.push(value); else out.notes.push(`环境变量 ${value} 没有写值，请补充`); break;
      case 'network': case 'net': out.network = value === 'bridge' || value === 'default' ? '' : value; break;
      case 'memory': out.memory = value; break;
      case 'cpus': out.cpus = value; break;
      case 'entrypoint': out.entrypoint = value; break;
      case 'stop-timeout': out.stop = value; break;
      case 'restart': out.restart = value !== 'no'; break;
      case 'mount': {
        const field = Object.fromEntries(value.split(',').map(item => { const cut = item.indexOf('='); return cut < 0 ? [item, 'true'] : [item.slice(0, cut), item.slice(cut + 1)]; }));
        const source = field.source || field.src, target = field.target || field.destination || field.dst, extra = Object.keys(field).filter(key => !['type', 'source', 'src', 'target', 'destination', 'dst', 'readonly', 'ro'].includes(key));
        if (['bind', 'volume', undefined].includes(field.type) && source && target && !extra.length) out.mounts.push(`${source}:${target}${field.readonly !== undefined || field.ro !== undefined ? ':ro' : ''}`);
        else out.options.push('--mount=' + value);
        break;
      }
      case 'env-file': out.notes.push(`--env-file ${value} 的内容请填到“环境变量”`); break;
      case 'rm': out.notes.push('忽略 --rm：容器由 JarPilot 管理'); break;
      case 'detach': case 'attach': case 'sig-proxy': case 'cidfile': case 'pull': case 'quiet': case 'help': break;
      default: out.options.push(value === null ? '--' + name : `--${name}=${value}`);
    }
  }
  if ([...out.mounts, ...out.ports, ...out.env, out.image].some(item => /\$[({A-Za-z]|^~|`/.test(item))) out.notes.push('命令里有变量（如 $PWD、~），请改成实际的值');
  const anonymous = out.mounts.filter(item => !item.includes(':'));
  if (anonymous.length) { out.mounts = out.mounts.filter(item => item.includes(':')); out.notes.push(`挂载 ${anonymous.join('、')} 没有指定宿主机路径，请补充`); }
  return out;
}

function containerLines(id) { return document.getElementById(id).value.split(/\r?\n/).map(line => line.trim()).filter(Boolean); }
function parseContainerEnv(text) {
  const env = {};
  for (const line of String(text).split(/\r?\n/)) {
    if (!line.trim() || line.trim()[0] === '#') continue;
    const cut = line.indexOf('=');
    const name = cut < 0 ? '' : line.slice(0, cut).trim();
    if (!/^[A-Za-z_][A-Za-z0-9_.-]*$/.test(name)) return { error: `环境变量 ${line.trim().slice(0, 60)} 无效，每行应为 名称=值` };
    env[name] = line.slice(cut + 1);
  }
  return { env };
}

// ---- 表单 ----
// p is the id prefix: "ct" when deploying, "ce" when editing.
function containerConfigHtml(p, spec, node) {
  const c = spec.container || {}, area = (id, label, value, placeholder, hint, rows = 3) => `<div><label for="${p}_${id}">${label}</label><textarea id="${p}_${id}" rows="${rows}" spellcheck="false" style="width:100%;font-family:ui-monospace,monospace" placeholder="${esc(placeholder)}">${esc(value)}</textarea><div class="f-hint">${hint}</div></div>`;
  const multi = Object.keys(spec.env || {}).filter(name => /[\r\n]/.test(spec.env[name]));
  const env = Object.keys(spec.env || {}).filter(name => !multi.includes(name)).sort().map(name => name + '=' + spec.env[name]).join('\n');
  return `<section class="form-sec"><h3>访问</h3><div class="form-grid">
      ${area('ports', '端口映射', (c.ports || []).join('\n'), '8080:80\n127.0.0.1:9000:9000', '每行一个，宿主机端口:容器端口；加 IP 限制来源，UDP 写 53:53/udp')}
      <div><label for="${p}_network">网络</label><input id="${p}_network" list="${p}_networks" value="${esc(c.network || '')}" placeholder="默认（bridge）" autocomplete="off"><datalist id="${p}_networks"></datalist><div class="f-hint">host 直接用机器网络，不需要端口映射；填自建网络名可按服务名互访</div></div>
    </div></section>
    <section class="form-sec"><h3>数据与配置</h3><div class="form-grid">
      ${area('mounts', '目录挂载', (c.mounts || []).join('\n'), './conf/app.conf:/etc/app/app.conf:ro\n/data/app:/data\napp-data:/var/lib/app', './ 开头放在服务目录，可在“文件”里上传；/ 开头是机器上的路径；只写名称是数据卷；只读加 :ro', 4)}
      ${area('env', '环境变量', env, 'TZ=Asia/Shanghai\nSPRING_PROFILES_ACTIVE=prod', `每行一个 名称=值，值不用加引号${multi.length ? '；' + esc(multi.join('、')) + ' 的值有换行，保持不变' : ''}`, 4)}
    </div></section>`;
}
function containerAdvancedHtml(p, spec) {
  const c = spec.container || {};
  return `<div><label for="${p}_command">启动命令</label><input id="${p}_command" value="${esc(joinShellWords(c.command))}" placeholder="默认用镜像自带的"><div class="f-hint">相当于 docker run 镜像名后面的部分</div></div>
      <div><label for="${p}_entrypoint">入口程序</label><input id="${p}_entrypoint" value="${esc(c.entrypoint || '')}" placeholder="默认用镜像自带的"></div>
      <div><label for="${p}_memory">内存上限</label><input id="${p}_memory" value="${esc(c.memory || '')}" placeholder="不限，例如 512m、2g"></div>
      <div><label for="${p}_cpus">CPU 上限</label><input id="${p}_cpus" value="${esc(c.cpus || '')}" placeholder="不限，例如 0.5、2"></div>
      <div><label for="${p}_stop">停止等待（秒）</label><input id="${p}_stop" type="number" min="0" max="600" value="${c.stop_seconds || ''}" placeholder="15"><div class="f-hint">超过后强制结束</div></div>
      <div class="f-wide"><label for="${p}_options">其它参数</label><input id="${p}_options" value="${esc(joinShellWords(c.options))}" placeholder="--shm-size 1g --ulimit nofile=65535 --add-host db:10.0.0.5"><div class="f-hint">docker run 的其它选项，空格分隔；不能填 --name、--restart、-d 等由 JarPilot 管理的选项</div></div>`;
}
// Fills spec.container and spec.env; returns a message if something is wrong.
function readContainerConfig(p, spec) {
  const c = spec.container, words = {};
  for (const [id, label] of [['command', '启动命令'], ['options', '其它参数']]) {
    words[id] = splitShellWords(v(`${p}_${id}`));
    if (!words[id]) return label + '里有没有成对的引号';
  }
  const parsed = parseContainerOptions(words.options);
  if (parsed.error) return '其它参数：' + parsed.error;
  if (parsed.rest.length) return `其它参数里的 ${parsed.rest[0]} 不是以 - 开头的选项`;
  const env = parseContainerEnv(document.getElementById(`${p}_env`).value);
  if (env.error) return env.error;
  for (const name of Object.keys(spec.env || {})) if (/[\r\n]/.test(spec.env[name]) && !(name in env.env)) env.env[name] = spec.env[name];
  const set = (key, value) => { if (value === '' || value === undefined || Array.isArray(value) && !value.length) delete c[key]; else c[key] = value; };
  set('ports', containerLines(`${p}_ports`));
  set('mounts', containerLines(`${p}_mounts`));
  for (const key of ['network', 'memory', 'cpus', 'entrypoint']) set(key, v(`${p}_${key}`));
  set('command', words.command);
  set('options', parsed.options.map(([name, value]) => value === null ? '--' + name : `--${name}=${value}`));
  const stop = v(`${p}_stop`);
  if (stop && !(/^\d+$/.test(stop) && Number(stop) <= 600)) return '停止等待须为 0–600 秒';
  set('stop_seconds', stop ? Number(stop) : undefined);
  const badPort = (c.ports || []).find(value => !/^((\[[0-9a-f:.]+\]|[0-9.]+):)?\d{1,5}(-\d{1,5})?:\d{1,5}(-\d{1,5})?(\/(tcp|udp|sctp))?$/i.test(value));
  if (badPort) return `端口映射 ${badPort} 无效，应为 宿主机端口:容器端口，例如 8080:80`;
  const badMount = (c.mounts || []).find(value => !/^([A-Za-z]:[\\/][^:]*|[^:]+):\/[^:]+(:[A-Za-z,]+)?$/.test(value));
  if (badMount) return `目录挂载 ${badMount} 无效，应为 宿主机路径:容器内路径，例如 /data/app:/data`;
  if (Object.keys(env.env).length) spec.env = env.env; else delete spec.env;
  return '';
}

// ---- 镜像来源 ----
const containerSources = [['upload', '上传镜像包'], ['local', '机器上已有的镜像'], ['path', '机器上的镜像包文件'], ['pull', '从镜像仓库拉取']];
function containerSourceHtml(p) {
  return `<div class="form-grid">
      <div><label for="${p}_source">镜像来源 *</label><select id="${p}_source" onchange="containerSourceChanged('${p}')">${containerSources.map(([value, label]) => `<option value="${value}">${label}</option>`).join('')}</select></div>
      <div data-source="upload"><label>镜像包 *</label>${fileBox(p + '_file', '.tar,.gz,.tgz,.xz,.bz2,.zst', false, '未选择')}<div class="f-hint">docker save 导出的 .tar 或 .tar.gz，最大 2 GB</div></div>
      <div data-source="path"><label for="${p}_path">镜像包路径 *</label><input id="${p}_path" placeholder="/data/images/app.tar"><div class="f-hint">目标机器上的绝对路径，大小不限</div></div>
      <div data-source="local"><label for="${p}_local">镜像 *</label><select id="${p}_local" onchange="containerImageChosen('${p}')"><option value="">读取中…</option></select></div>
      <div data-source="upload path pull"><label for="${p}_image" id="${p}_image_label">镜像名</label><input id="${p}_image" spellcheck="false" autocomplete="off"><div class="f-hint" id="${p}_image_hint"></div></div>
      <div data-source="pull"><label for="${p}_user">仓库账号</label><input id="${p}_user" autocomplete="off"><div class="f-hint">公开仓库留空</div></div>
      <div data-source="pull"><label for="${p}_password">仓库密码</label><input id="${p}_password" type="password" autocomplete="new-password"><div class="f-hint">只用这一次，不保存在机器上</div></div>
      <div class="f-wide d-note" id="${p}_detail" role="status" style="margin:0"></div>
    </div>`;
}
function containerSourceChanged(p) {
  const source = v(p + '_source'), scope = document.getElementById(p + '_source').closest('.form-grid');
  scope.querySelectorAll('[data-source]').forEach(item => { item.hidden = !item.dataset.source.split(' ').includes(source); });
  const pull = source === 'pull', input = document.getElementById(p + '_image');
  document.getElementById(p + '_image_label').textContent = pull ? '镜像 *' : '镜像名';
  input.placeholder = pull ? 'harbor.example.com/app/shop:1.2' : '自动识别';
  document.getElementById(p + '_image_hint').textContent = pull ? '带仓库地址和标签' : '包里有多个镜像时填写要运行的一个';
  document.getElementById(p + '_detail').textContent = '';
  if (source === 'local') containerImageChosen(p);
}
// Reads the machine's images once per opened form.
async function loadContainerInfo(p, nodeId, current) {
  const state = document.getElementById(p + '_runtime');
  try {
    const info = await api('GET', `/api/nodes/${encodeURIComponent(nodeId)}/containers`);
    if (!current()) return null;
    const select = document.getElementById(p + '_local');
    if (select) {
      const named = (info.images || []).filter(item => item.image).sort((a, b) => a.image.localeCompare(b.image));
      const unnamed = (info.images || []).filter(item => !item.image);
      select.innerHTML = '<option value="">' + (named.length + unnamed.length ? '请选择' : '机器上没有镜像') + '</option>' + named.map(item => `<option value="${esc(item.image)}">${esc(item.image)}${item.size ? '（' + esc(item.size) + '）' : ''}</option>`).join('')
        + unnamed.map(item => `<option value="${esc(item.image_id)}">无名称 ${esc(item.image_id.replace('sha256:', '').slice(0, 12))}${item.size ? '（' + esc(item.size) + '）' : ''}</option>`).join('');
    }
    const networks = document.getElementById(p + '_networks');
    if (networks) networks.innerHTML = (info.networks || []).map(name => `<option value="${esc(name)}"></option>`).join('');
    if (state) {
      state.textContent = info.available ? `目标机器：${info.runtime === 'podman' ? 'Podman' : 'Docker'} ${info.version} · ${info.os}/${info.arch}，镜像须与之一致。` : '目标机器不能运行容器：' + info.reason;
      state.classList.toggle('warn-text', !info.available);
    }
    return info;
  } catch (e) {
    if (current() && state) { state.textContent = '读取容器环境失败：' + e.message; state.classList.add('warn-text'); }
    return null;
  }
}
async function containerImageChosen(p) {
  const box = document.getElementById(p + '_detail'), image = v(p + '_local'), nodeId = p === 'ct' ? serviceDrawerNode : updNodeId;
  box.textContent = '';
  if (!image || v(p + '_source') !== 'local') return;
  try {
    const { detail } = await api('GET', `/api/nodes/${encodeURIComponent(nodeId)}/containers?image=${encodeURIComponent(image)}`);
    if (!detail || !document.getElementById(p + '_local') || v(p + '_local') !== image) return;
    const add = (kind, value, text) => `<button type="button" onclick="addContainerLine('${p}','${kind}',${jsArg(value)})">${esc(text)}</button>`;
    const ports = (detail.ports || []).map(port => { const [number, proto] = port.split('/'); return add('ports', `${number}:${number}${proto && proto !== 'tcp' ? '/' + proto : ''}`, port); });
    const volumes = (detail.volumes || []).map(path => add('mounts', `./data${path}:${path}`, path));
    box.innerHTML = p !== 'ct' ? '' : [ports.length ? '镜像声明的端口（点击添加）：' + ports.join(' ') : '', volumes.length ? '声明的数据目录：' + volumes.join(' ') : ''].filter(Boolean).join('　');
  } catch (e) { if (document.getElementById(p + '_detail')) box.textContent = '读取镜像信息失败：' + e.message; }
}
function addContainerLine(p, kind, value) {
  const area = document.getElementById(`${p}_${kind}`), lines = area.value.split(/\r?\n/).filter(line => line.trim());
  if (!lines.includes(value)) lines.push(value);
  area.value = lines.join('\n');
}
// Returns the request parts, or reports what is missing.
function readContainerSource(p) {
  const source = v(p + '_source');
  const fail = message => { toast(message, true); return null; };
  if (source === 'upload') {
    const file = document.getElementById(p + '_file').files[0];
    if (!file) return fail('请选择镜像包');
    if (file.size > 2 * 1024 * 1024 * 1024) return fail('镜像包超过 2 GB，请先复制到目标机器，再用“机器上的镜像包文件”');
    if (/\.zip$/i.test(file.name)) return fail('zip 请先解压，上传其中的 .tar 镜像包');
    return { source: { type: 'upload' }, file, image: v(p + '_image') };
  }
  if (source === 'path') {
    if (!/^(\/|[A-Za-z]:[\\/])/.test(v(p + '_path'))) return fail('请填写目标机器上镜像包的绝对路径');
    return { source: { type: 'path', path: v(p + '_path') }, image: v(p + '_image') };
  }
  if (source === 'local') return v(p + '_local') ? { source: { type: 'local' }, image: v(p + '_local') } : fail('请选择机器上的镜像');
  if (!v(p + '_image')) return fail('请填写要拉取的镜像');
  return { source: { type: 'pull', username: v(p + '_user'), password: document.getElementById(p + '_password').value }, image: v(p + '_image') };
}
async function sendContainerRequest(url, parts, fields, label) {
  if (parts.file) {
    const form = new FormData();
    form.append('request', JSON.stringify({ fields }));
    form.append('file', parts.file);
    return uploadWithProgress(url, form, label);
  }
  return api('POST', url, { source: parts.source, fields });
}

// ---- 添加服务 ----
let containerInfo = null, containerRunDirty = false;
// solo: opened from the machine header, showing only this form.
function toggleContainer(open, solo = false) {
  const shouldOpen = open === undefined ? !serviceDrawerIs('container') : open;
  if (!shouldOpen) { if (serviceDrawerIs('container')) closeDrawers(); return; }
  const node = nodes.find(n => n.id === selId);
  if (!node || !node.containers || !openServiceDrawer('container', solo)) return;
  const nodeId = serviceDrawerNode, wrap = document.getElementById('containerWrap');
  if (!document.getElementById('containerFields')) {
    const spec = { container: {} };
    containerRunDirty = false;
    wrap.innerHTML = `<fieldset id="containerFields" class="plain-fieldset">
      <div id="ct_runtime" class="d-note" role="status">正在读取目标机器的容器环境…</div>
      <div id="ct_tabs" class="page-tabs" role="tablist" aria-label="部署容器" onkeydown="containerTabKey(event)">
        <button type="button" role="tab" id="ct_tab_command" aria-controls="ct_pane_command" onclick="setContainerTab('command')">命令</button>
        <button type="button" role="tab" id="ct_tab_other" aria-controls="ct_pane_other" onclick="setContainerTab('other')">其他</button>
      </div>
      <div id="ct_pane_command" role="tabpanel" aria-labelledby="ct_tab_command">
        <section class="form-sec"><h3>docker run 命令</h3>
          <div class="f-hint" style="margin:0 0 8px">粘贴现成的命令，点“填入表单”拆到“其他”标签的各项，也可以直接部署。镜像不在机器上时，到“其他”里上传镜像包或选择拉取。</div>
          <textarea id="ct_run" rows="6" spellcheck="false" aria-label="docker run 命令" style="width:100%;font-family:ui-monospace,monospace" placeholder="docker run -d --name shop -p 8080:80 -v /data/shop:/data -e TZ=Asia/Shanghai shop:1.2" oninput="containerRunDirty=true"></textarea>
          <div class="responsive-toolbar" style="margin:8px 0 0"><button type="button" onclick="importDockerRun()">填入表单</button><span id="ct_run_note" class="d-note" style="margin:0" role="status"></span></div></section>
      </div>
      <div id="ct_pane_other" role="tabpanel" aria-labelledby="ct_tab_other" hidden>
      <section class="form-sec"><h3>镜像</h3>${containerSourceHtml('ct')}</section>
      <section class="form-sec"><h3>基本信息</h3><div class="form-grid">
        <div><label for="ct_name">服务名 *</label><input id="ct_name" placeholder="shop" oninput="containerNameChanged()"><div class="f-hint">也是容器名，机器内唯一</div></div>
        <div><label for="ct_label">中文名称 / 备注</label><input id="ct_label" placeholder="商城"></div>
        <div class="f-wide chk" id="ct_replace_row" hidden><input type="checkbox" id="ct_replace"><label for="ct_replace">删除同名旧容器（移除服务时保留的，没有挂载出来的数据会一起删除）</label></div>
      </div></section>
      ${containerConfigHtml('ct', spec, node)}
      <section class="form-sec"><h3>监管</h3><div class="form-grid">
        <div><label for="ct_check">健康检查</label><input id="ct_check" placeholder="8080"><div class="f-hint">填宿主机端口或 HTTP 地址；留空用镜像自带的检查</div></div>
        <div class="chk"><input type="checkbox" id="ct_auto" checked><label for="ct_auto">Agent 启动时自动拉起</label></div>
        <div class="f-wide f-inline"><input type="checkbox" id="ct_restart" checked onchange="document.getElementById('ct_retries').disabled=!this.checked">
          <label for="ct_restart" style="margin:0">崩溃自动重启，连续失败</label>
          <input type="number" id="ct_retries" class="f-num" value="10" min="0" aria-label="连续失败次数">
          <label for="ct_restart" style="margin:0" title="连续失败达到该次数后放弃；稳定运行 5 分钟后计数清零">次后放弃（0 = 不限）</label></div>
      </div></section>
      <details class="form-sec" id="ct_more"><summary>更多设置<small>启动命令、资源上限、其它 docker 参数</small></summary><div class="form-grid">${containerAdvancedHtml('ct', spec)}
        <div><label for="ct_depends">启动依赖</label><input id="ct_depends" placeholder="service-b, service-c"><div class="f-hint">同一机器上要先启动的服务名，逗号分隔</div></div></div></details>
      </div>
      <div id="containerError" class="err-text" role="alert"></div>
      <div id="containerResult" class="d-note" role="status"></div>
      <div class="form-actions"><span class="d-foot-note">容器由 Docker 运行，Agent 停止或升级不影响它。</span><button onclick="addContainer(false)">只部署</button><button class="primary" onclick="addContainer(true)">部署并启动</button></div>
    </fieldset>`;
    containerSourceChanged('ct');
    containerInfo = null;
    loadContainerInfo('ct', nodeId, () => serviceDrawerIs('container', nodeId) && !!document.getElementById('ct_runtime')).then(info => { if (info) { containerInfo = info; containerNameChanged(); } });
  }
  setContainerTab('command'); // every opening starts on the command
  document.getElementById('containerFields').disabled = serviceCreateBusy.has(JSON.stringify([nodeId, 'container']));
}
function setContainerTab(tab) {
  for (const key of ['command', 'other']) {
    const button = document.getElementById('ct_tab_' + key), pane = document.getElementById('ct_pane_' + key);
    if (!button || !pane) return;
    button.setAttribute('aria-selected', String(key === tab));
    button.tabIndex = key === tab ? 0 : -1;
    pane.hidden = key !== tab;
  }
}
function containerTabKey(event) {
  const tab = { ArrowLeft: 'command', ArrowRight: 'other', Home: 'command', End: 'other' }[event.key];
  if (!tab) return;
  event.preventDefault();
  setContainerTab(tab);
  document.getElementById('ct_tab_' + tab).focus();
}
function containerTab() { return document.getElementById('ct_pane_command')?.hidden === false ? 'command' : 'other'; }
function containerNameChanged() {
  const name = v('ct_name'), old = containerInfo && (containerInfo.containers || []).find(item => item.name === name && item.orphan);
  document.getElementById('ct_replace_row').hidden = !old;
  if (!old) document.getElementById('ct_replace').checked = false;
}
function importDockerRun() {
  const note = document.getElementById('ct_run_note'), parsed = parseDockerRun(document.getElementById('ct_run').value);
  if (parsed.error) { note.textContent = parsed.error; return false; }
  containerRunDirty = false;
  const set = (id, value) => { document.getElementById('ct_' + id).value = value; };
  if (parsed.name) set('name', parsed.name);
  set('ports', parsed.ports.join('\n')); set('mounts', parsed.mounts.join('\n')); set('env', parsed.env.join('\n'));
  for (const id of ['network', 'memory', 'cpus', 'entrypoint', 'stop']) set(id, parsed[id]);
  set('command', joinShellWords(parsed.command)); set('options', joinShellWords(parsed.options));
  if (parsed.restart !== null) { document.getElementById('ct_restart').checked = parsed.restart; document.getElementById('ct_retries').disabled = !parsed.restart; }
  const local = [...document.getElementById('ct_local').options].find(option => option.value && (option.value === parsed.image || option.value === parsed.image + ':latest'));
  if (local) { set('source', 'local'); containerSourceChanged('ct'); set('local', local.value); containerImageChosen('ct'); }
  else { set('image', parsed.image); if (v('ct_source') === 'local') { set('source', 'upload'); containerSourceChanged('ct'); } }
  if (parsed.command.length || parsed.options.length || parsed.memory || parsed.cpus || parsed.entrypoint) document.getElementById('ct_more').open = true;
  containerNameChanged();
  note.textContent = ['已填入“其他”标签', local ? '' : `镜像 ${parsed.image} 不在机器上，请到“其他”里上传镜像包或选择拉取`, ...parsed.notes].filter(Boolean).join('；') + '。';
  return true;
}
async function addContainer(start) {
  const nodeId = serviceDrawerNode, node = nodes.find(n => n.id === nodeId);
  if (!serviceDrawerAllowed(nodeId) || !node || !node.containers || selId !== nodeId || !serviceDrawerIs('container', nodeId)) return;
  const key = JSON.stringify([nodeId, 'container']); if (serviceCreateBusy.has(key)) return;
  // Deploying from the command tab uses the pasted command.
  if (containerTab() === 'command' && containerRunDirty && v('ct_run') && !importDockerRun()) { toast('docker run 命令无法识别：' + document.getElementById('ct_run_note').textContent, true); return; }
  // Problems are in the form, so show it.
  const formProblem = message => { setContainerTab('other'); if (message) toast(message, true); };
  const name = v('ct_name');
  if (!/^[A-Za-z0-9][A-Za-z0-9_.-]+$/.test(name)) { formProblem('服务名至少 2 位，只能用英文、数字、点、横线和下划线。'); return; }
  if ((node.services || []).some(s => s.name === name)) { formProblem('服务名已存在，请换一个名称。'); return; }
  const parts = readContainerSource('ct');
  if (!parts) { formProblem(''); return; }
  const spec = { name, label: v('ct_label') || undefined, container: { image: parts.image }, auto_start: document.getElementById('ct_auto').checked,
    restart: { enabled: document.getElementById('ct_restart').checked, max_retries: retriesVal('ct_retries'), backoff_seconds: 3 } };
  const problem = readContainerConfig('ct', spec);
  if (problem) { formProblem(problem); document.getElementById('containerError').textContent = problem; return; }
  const check = v('ct_check');
  if (check) spec.health_check = { type: check.startsWith('http') ? 'http' : 'tcp', target: check, startup_grace_seconds: 10 };
  const depends = parseServiceDependencies(v('ct_depends'));
  if (depends.length) spec.depends_on = depends;
  if (depends.includes(name)) { formProblem('服务不能依赖自身'); return; }
  const form = document.getElementById('containerFields'), result = document.getElementById('containerResult'), error = document.getElementById('containerError');
  serviceCreateBusy.add(key); form.disabled = true; error.textContent = '';
  result.textContent = parts.file ? '' : { pull: '正在拉取镜像，大镜像可能需要几分钟…', path: '正在导入镜像包…' }[parts.source.type] || '正在部署…';
  try {
    const reply = await sendContainerRequest(`/api/nodes/${encodeURIComponent(nodeId)}/containers`, parts, { spec, start, replace: document.getElementById('ct_replace').checked }, '部署容器 ' + name);
    const failed = reply.start_error;
    if (serviceDrawerIs('container', nodeId)) {
      const warnings = (reply.warnings || []).map(text => `<div class="warn-text">${esc(text)}</div>`).join('');
      result.innerHTML = `<strong>${failed ? '已部署，但没有启动成功' : '已部署'} ${esc(name)}</strong><div>镜像：${esc(reply.image || '')}</div><div>服务目录：${esc(reply.path || '')}</div>${warnings}`;
      if (failed) error.textContent = '启动失败：' + failed;
      document.getElementById('ct_password').value = '';
    }
    toast(failed ? '已部署，但启动失败：' + failed : (start ? '已部署并启动 ' : '已部署 ') + name, !!failed);
    refresh();
  } catch (e) {
    if (serviceDrawerIs('container', nodeId)) { error.textContent = '部署失败：' + e.message; result.textContent = ''; }
    toast('部署失败：' + e.message, true);
  } finally { serviceCreateBusy.delete(key); form.disabled = false; progHide(); }
}

// ---- 修改服务 ----
const containerPages = new Map();
let containerImageBusy = '', containerImageRound = 0; // a new round starts with an empty form
async function loadContainerUpdData(nodeId, service, base, ticket) {
  const target = { node: nodeId, service, base, key: JSON.stringify([nodeId, service]) };
  const read = url => api('GET', url).then(data => ({ data: data || {}, error: null })).catch(e => ({ data: {}, error: e.message }));
  const [detail, files] = await Promise.all([read(base), read(`${base}/files?tree=1`)]);
  if (ticket !== updLoadTicket || selId !== nodeId || updNodeId !== nodeId || updSvc !== service) return;
  containerPages.set(target.key, { spec: detail.data.spec || null, error: detail.error });
  updFileErr = files.error; updFiles = files.data.files || [];
  acceptServiceFileTree(target, files.data, files.error);
  renderUpd();
  const tree = currentServiceFileTarget();
  if (tree) refreshExpandedServiceTree(tree);
}
// Passwords given on the command line are not put on show.
function maskContainerWords(words) {
  const secret = /^--?[\w.-]*(pass|password|passwd|auth|secret|token)$/i;
  let hide = false;
  return (words || []).map(word => {
    const cut = word.indexOf('=');
    if (cut > 0 && secret.test(word.slice(0, cut))) { hide = false; return word.slice(0, cut) + '=******'; }
    const out = hide && !word.startsWith('-') ? '******' : word;
    hide = secret.test(word);
    return out;
  }).map(word => word.includes('******') ? word : joinShellWords([word])).join(' ');
}
function containerOverviewHtml(svc, spec) {
  const c = spec.container, list = values => (values || []).map(value => `<div>${esc(value)}</div>`).join('') || '无';
  const names = Object.keys(spec.env || {}).sort();
  const rows = [
    ['镜像', esc(c.image)], ['镜像 ID', esc((c.image_id || '').replace('sha256:', '').slice(0, 12) || '—')],
    ['容器', svc.container && svc.container.id ? `${esc(spec.name)}（${esc(svc.container.id)}）` : esc(spec.name)], ['运行环境', c.runtime === 'podman' ? 'Podman' : 'Docker'],
    ...(svc.last_error && svc.state !== 'running' ? [['失败原因', `<span class="redis-warn">${esc(svc.last_error)}</span>`]] : []),
    ['端口映射', list(c.ports)], ['网络', esc(c.network || '默认（bridge）')], ['目录挂载', list(c.mounts)],
    ['环境变量', names.length ? esc(names.join('、')) : '无'],
    ...(c.entrypoint ? [['入口程序', esc(c.entrypoint)]] : []), ...(c.command && c.command.length ? [['启动命令', esc(maskContainerWords(c.command))]] : []),
    ['资源上限', esc(`内存 ${c.memory || '不限'} · CPU ${c.cpus || '不限'}`)], ...(c.options && c.options.length ? [['其它参数', esc(maskContainerWords(c.options))]] : []),
    ['服务目录', esc(spec.workdir || '')],
  ];
  return `<section class="form-sec"><h3>容器</h3><div class="redis-kv">${rows.map(([name, value]) => `<span>${name}</span><div>${value}</div>`).join('')}</div>
    <div class="d-note">环境变量只列名称，命令里的密码不显示，都在“编辑配置”里查看。Agent 停止或升级时容器继续运行。</div></section>`;
}
function containerImageHtml(svc, spec) {
  const c = spec.container, busy = containerImageBusy ? 'disabled' : '';
  const rows = (c.history || []).map(item => `<tr><td>${esc(item.at || '')}</td><td>${esc(item.image)}</td><td>${esc(item.image_id.replace('sha256:', '').slice(0, 12))}</td><td><button ${busy} onclick="rollbackContainerImage(${jsArg(item.image_id)},${jsArg(item.image)})">回到此镜像</button></td></tr>`).join('');
  return `<section class="form-sec"><h3>更新镜像</h3>
      <div class="d-note">当前：${esc(c.image)}（${esc((c.image_id || '').replace('sha256:', '').slice(0, 12))}）。${serviceActive(svc) ? '会停止现有容器并用新镜像启动；新镜像不能正常运行时自动恢复原来的容器。' : '服务未运行，只更换镜像，启动后生效。'}端口、挂载和环境变量不变。</div>
      <fieldset id="containerImageFields" class="plain-fieldset" ${busy}>
      <div id="ce_runtime" class="d-note" role="status"></div>
      ${containerSourceHtml('ce')}
      <div style="margin:8px 0 10px"><button class="primary" onclick="updateContainerImage()">更新镜像</button> <span id="containerImageNote" class="d-note" style="display:inline;margin:0" role="status">${esc(containerImageBusy)}</span></div></fieldset>
      <div id="containerImageError" class="err-text" role="alert"></div></section>
    <section class="form-sec"><h3>历史镜像</h3>${rows ? `<div class="table-scroll"><table><thead><tr><th>替换时间</th><th>镜像</th><th>镜像 ID</th><th>操作</th></tr></thead><tbody>${rows}</tbody></table></div><div class="d-note">最多保留 5 个。镜像仍占用机器磁盘，不需要时可在机器上用 docker image rm 删除。</div>`
      : '<div class="d-note">还没有换过镜像。</div>'}</section>`;
}
function renderContainerUpd(svc, node) {
  const target = currentServiceFileTarget(), page = target && containerPages.get(target.key), body = document.getElementById('updBody');
  if (!page) { body.innerHTML = '<div class="empty">加载中…</div>'; return; }
  if (!page.spec || !page.spec.container) { body.innerHTML = updTabsHtml(svc, node, { overview: `<div class="d-note redis-warn">读取服务定义失败：${esc(page.error || '未知错误')}</div>` }); return; }
  // A refresh must not empty a form that is being filled in.
  const keep = document.getElementById('containerImageFields'), form = keep && keep.dataset.key === target.key && keep.dataset.round === String(containerImageRound) ? keep : null;
  const failure = form && document.getElementById('containerImageError').textContent;
  const files = `<div class="responsive-toolbar" style="margin-bottom:8px"><button onclick="pickFiles()">上传文件</button>
      ${canServiceOperate() && node.file_manage ? `<button type="button" onclick="createServiceFolder('', currentServiceFileTarget())">新建文件夹</button>` : ''}
      <span class="d-note" style="display:inline;margin:0">这里是服务目录，挂载里 ./ 开头的路径就在此目录下；修改后重启生效</span></div>
    ${updFileErr ? agentTooOld(updFileErr) : `<div id="serviceFileTreeBody">${serviceFileTreeHtml(target)}</div>`}`;
  body.innerHTML = updTabsHtml(svc, node, { overview: containerOverviewHtml(svc, page.spec), image: containerImageHtml(svc, page.spec), files, proxy: proxySectionHtml() });
  const fields = document.getElementById('containerImageFields');
  if (!fields) return;
  if (form) {
    fields.replaceWith(form);
    form.disabled = !!containerImageBusy;
    document.getElementById('containerImageNote').textContent = containerImageBusy;
    document.getElementById('containerImageError').textContent = failure;
    return;
  }
  fields.dataset.key = target.key; fields.dataset.round = String(containerImageRound);
  containerSourceChanged('ce');
  if (updTab === 'image') loadContainerImages();
}
// The images are only read when the tab is opened.
function loadContainerImages() {
  const fields = document.getElementById('containerImageFields');
  if (!fields || fields.dataset.loaded) return;
  fields.dataset.loaded = '1';
  const nodeId = updNodeId;
  loadContainerInfo('ce', nodeId, () => updNodeId === nodeId && !!document.getElementById('ce_runtime'));
}
async function sendContainerImage(parts, fields, label, confirmText) {
  const target = currentServiceFileTarget(), svc = updService();
  if (!target || containerImageBusy) return;
  if (!confirm(confirmText)) return;
  const current = () => updNodeId === target.node && updSvc === target.service && document.getElementById('updDrawer').classList.contains('open');
  containerImageBusy = parts.file ? '正在上传并更新…' : '正在更新，请勿重复操作…';
  const fieldset = document.getElementById('containerImageFields');
  if (fieldset) fieldset.disabled = true;
  document.getElementById('containerImageNote').textContent = containerImageBusy;
  document.getElementById('containerImageError').textContent = '';
  try {
    const reply = await sendContainerRequest(`/api/nodes/${encodeURIComponent(target.node)}/services/${encodeURIComponent(target.service)}/container`, parts, fields, label);
    containerImageBusy = ''; containerImageRound++;
    toast(reply.started ? `已更新到 ${reply.image} 并运行正常` : `已换成 ${reply.image}，启动后生效`);
    refresh();
    if (current()) loadUpdData();
  } catch (e) {
    containerImageBusy = '';
    toast('更新失败：' + e.message, true);
    if (current() && document.getElementById('containerImageError')) {
      document.getElementById('containerImageError').textContent = '更新失败：' + e.message;
      document.getElementById('containerImageNote').textContent = '';
      document.getElementById('containerImageFields').disabled = false;
    }
    refresh();
  } finally { progHide(); }
}
function updateContainerImage() {
  const parts = readContainerSource('ce');
  if (!parts) return;
  const running = serviceActive(updService());
  return sendContainerImage(parts, { image: parts.image }, '更新镜像 ' + updSvc, `确认更新 ${updSvc} 的镜像？\n\n${running ? '服务会短暂中断；新镜像不能正常运行时自动恢复原来的容器。没有挂载出来的文件不会带到新容器。' : '服务未运行，启动后使用新镜像。'}`);
}
function rollbackContainerImage(id, image) {
  return sendContainerImage({ source: { type: 'history' } }, { history_id: id }, '回到镜像 ' + image, `确认让 ${updSvc} 回到镜像 ${image}？\n\n${serviceActive(updService()) ? '服务会短暂中断。' : ''}端口、挂载和环境变量保持现在的设置。`);
}

function editContainerSpec(s) {
  const node = nodes.find(n => n.id === selId) || {};
  document.getElementById('updBody').innerHTML = `
    <h3 class="d-sec">编辑配置 · ${esc(s.name)}</h3>
    <section class="form-sec"><h3>基本</h3><div class="form-grid">
      <div><label for="e_label">中文名称 / 备注</label><input id="e_label" value="${esc(s.label || '')}"></div>
      <div><label>镜像</label><input value="${esc(s.container.image)}" readonly><div class="f-hint">在“镜像”里更换</div></div>
    </div></section>
    ${containerConfigHtml('ce', s, node)}
    <section class="form-sec"><h3>监管</h3><div class="form-grid">${specSuperviseHtml(s, true, '健康检查（留空用镜像自带的）')}</div></section>
    <details class="form-sec"><summary>更多设置<small>启动命令、资源上限、其它 docker 参数</small></summary><div class="form-grid">${containerAdvancedHtml('ce', s)}</div></details>
    <div id="containerSpecError" class="err-text" role="alert"></div>
    <div class="form-actions"><span class="d-foot-note">保存后下次启动或重启时重建容器，没有挂载出来的文件不会带到新容器</span><button onclick="editingSpec=false;renderUpd()">返回</button>
      ${roleActionAllowed('service.control') ? '<button onclick="saveSpec(true)">保存并重启</button>' : ''}<button class="primary" onclick="saveSpec()">保存</button></div>`;
}
async function saveContainerSpec(restart) {
  const s = JSON.parse(JSON.stringify(specCache)), target = { node: updNodeId, service: updSvc, base: svcBase(updSvc) };
  const error = document.getElementById('containerSpecError');
  error.textContent = '';
  s.label = v('e_label') || undefined;
  const problem = readContainerConfig('ce', s);
  if (problem) { error.textContent = problem; toast(problem, true); return; }
  if (!applySpecSupervise(s)) return;
  const deploy = retriesVal0('e_deploy_timeout');
  s.deploy_timeout_seconds = deploy || undefined;
  if (restart && !confirm(`确认保存并重启 ${target.service}？\n\n配置有变动时会重建容器，没有挂载出来的文件不会带到新容器。`)) return;
  try { await api('PUT', target.base, s); }
  catch (e) { if (document.getElementById('containerSpecError')) error.textContent = '保存失败：' + e.message; toast('保存失败：' + e.message, true); return; }
  const current = updNodeId === target.node && updSvc === target.service;
  if (current) editingSpec = false;
  toast('配置已保存，重启服务后生效');
  if (restart) await doAct(target.service, 'restart', true, target.node); else refresh();
  if (current) loadUpdData();
}
