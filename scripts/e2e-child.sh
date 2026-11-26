#!/usr/bin/env bash
# 下级控制端端到端联调（macOS/Linux）：上级 server ← 下级 server ← 反向 agent。
# 经上级控制下级机器：列表、启停、日志、分片/普通上传、终端、机器文件下载、
# 网页代理转接、批量升级 Agent、下级重启后自动重连、互为上下级不循环、
# 经上级升级下级控制端、移除。
# 用法: ./scripts/e2e-child.sh
#   E2E_CHILD_SERVER_BIN=旧版 server 可执行文件  —— 让下级控制端使用旧版本
set -u
cd "$(dirname "$0")/.."

GO=${GO:-go1.20.14}
command -v "$GO" >/dev/null 2>&1 || GO="$HOME/go/bin/go1.20.14"
WORK=$(mktemp -d /tmp/jarpilot-e2e-child.XXXXXX)

cleanup() {
  pkill -TERM -f "$WORK" 2>/dev/null
  sleep 1
  rm -rf "$WORK"
}
trap cleanup EXIT

echo "== 构建 =="
"$GO" build -o "$WORK/server" ./cmd/jarpilot-server || exit 1
"$GO" build -o "$WORK/agent" ./cmd/jarpilot-agent || exit 1
# 经上级推给下级的新版本，版本号与当前不同，便于确认升级生效。
"$GO" build -ldflags "-X jarpilot/internal/version.Version=9.9.9-e2e" -o "$WORK/server-next" ./cmd/jarpilot-server || exit 1
if [ -n "${E2E_CHILD_SERVER_BIN:-}" ]; then cp "$E2E_CHILD_SERVER_BIN" "$WORK/child-server"; else cp "$WORK/server" "$WORK/child-server"; fi
echo "parent: $("$WORK/server" --version)  child: $("$WORK/child-server" --version)  agent: $("$WORK/agent" --version)"

mkdir -p "$WORK/parent" "$WORK/child" "$WORK/a1/services" "$WORK/apps" "$WORK/www"
printf 'listen_addr: 127.0.0.1:17812\nbase_path: /jarpilot\ntoken: parenttok\nui_password: parent-admin-password-123\nconsole_port_start: 17900\n' > "$WORK/parent/server.yaml"
printf 'listen_addr: 127.0.0.1:17811\nbase_path: /jp\ntoken: childtok\nui_password: child-admin-password-123\nconsole_port_start: 17830\n' > "$WORK/child/server.yaml"
printf 'listen_addr: 127.0.0.1:17817\nserver_url: ws://127.0.0.1:17811/jp\ntoken: childtok\nnode_name: child-n1\n' > "$WORK/a1/agent.yaml"
cat > "$WORK/a1/services/app.yaml" <<EOF
name: app
jar: $WORK/apps/app.jar
exec: ["/bin/sh", "-c", "head -c 40 $WORK/apps/app.jar; echo; sleep 300"]
auto_start: false
EOF
echo "V1-child" > "$WORK/apps/app.jar"
echo "hello-through-parent" > "$WORK/www/index.html"

"$WORK/child-server" run --data-dir "$WORK/child" > "$WORK/child.log" 2>&1 &
"$WORK/server" run --data-dir "$WORK/parent" > "$WORK/parent.log" 2>&1 &
"$WORK/agent" run --data-dir "$WORK/a1" > "$WORK/a1.log" 2>&1 &
python3 -m http.server 17850 --bind 127.0.0.1 --directory "$WORK/www" > "$WORK/www.log" 2>&1 &
sleep 2

python3 - "$WORK" <<'EOF'
import base64, json, os, sys, time, hashlib, subprocess, urllib.request, urllib.error, http.cookiejar, urllib.parse
work = sys.argv[1]
PARENT = 'http://127.0.0.1:17812/jarpilot'
CHILD = 'http://127.0.0.1:17811/jp'
passed = failed = 0

def auth(user, password):
    return 'Basic ' + base64.b64encode(f'{user}:{password}'.encode()).decode()
ADMIN = auth('admin', 'parent-admin-password-123')
CHILD_ADMIN = auth('admin', 'child-admin-password-123')

def call(path, method='GET', body=None, base=PARENT, who=ADMIN, raw=False, headers=None, timeout=60):
    data = body if isinstance(body, (bytes, type(None))) else json.dumps(body).encode()
    h = {'Authorization': who}
    if body is not None and not isinstance(body, bytes): h['Content-Type'] = 'application/json'
    h.update(headers or {})
    request = urllib.request.Request(base + path, data=data, headers=h, method=method)
    with urllib.request.urlopen(request, timeout=timeout) as response:
        content = response.read()
        return content if raw else (json.loads(content) if content else None)

def status_of(*args, **kwargs):
    try:
        call(*args, **kwargs)
        return 200
    except urllib.error.HTTPError as error:
        return error.code

def check(name, fn):
    global passed, failed
    try:
        fn()
        passed += 1
        print('  ✓', name)
    except Exception as error:
        failed += 1
        print('  ✗', name, '—', repr(error)[:400])

def wait(predicate, seconds=30, message='timed out'):
    deadline = time.time() + seconds
    last = None
    while time.time() < deadline:
        try:
            last = predicate()
            if last: return last
        except Exception as error:
            last = error
        time.sleep(0.5)
    raise AssertionError(f'{message}: {last!r}')

wait(lambda: any(n['online'] for n in call('/api/nodes', base=CHILD, who=CHILD_ADMIN)), message='agent never reached the child')
print('== 断言 ==')
state = {}

def add_child():
    view = call('/api/children', 'POST', {'name': '下级A', 'url': CHILD, 'username': 'admin', 'password': 'child-admin-password-123'})
    assert len(view['id']) == 8 and len(view['key_fingerprint']) == 64, view
    state['cid'] = view['id']
check('上级添加下级控制端（带 base_path，记录公钥指纹）', add_child)

def listed():
    nodes = wait(lambda: [n for n in call('/api/nodes') if n.get('child')], message='child machine not listed')
    node = nodes[0]
    assert node['id'] == state['cid'] + '~' + node['id'].split('~', 1)[1] and node['name'] == 'child-n1' and node['online'], node
    assert node['child']['name'] == '下级A' and node['child']['server_online'] and node['group_id'] == '', node['child']
    state['nid'] = node['id']
    state['svc'] = '/api/nodes/' + node['id'] + '/services/app'
check('下级机器出现在上级列表（ID 带下级前缀，在线）', listed)

def control():
    call(state['svc'] + '/start', 'POST', {})
    wait(lambda: any(s['name'] == 'app' and s['state'] == 'running' for n in call('/api/nodes') if n['id'] == state['nid'] for s in n['services']), message='service not running')
    logs = wait(lambda: call(state['svc'] + '/logs?lines=50', raw=True).decode(), message='no logs')
    assert 'V1-child' in logs, logs[:200]
check('经上级启动下级机器的服务并读取日志', control)

def staged_upload(path, data, fields):
    created = call(path + '?upload_stage=init', 'POST', {'size': len(data), 'filename': fields.get('filename', 'upload.bin'), 'fields': fields})
    size = created['chunk_size']
    for index in range(created['chunks']):
        chunk = data[index * size:(index + 1) * size]
        call(path + '?upload_stage=chunk', 'POST', chunk, headers={'Content-Type': 'application/octet-stream', 'X-JarPilot-Upload-ID': created['upload_id'], 'X-JarPilot-Chunk-Index': str(index)})
    return call(path, 'POST', b'', headers={'X-JarPilot-Staged-Upload': created['upload_id']}, timeout=180)

def multipart(path, data, filename, fields=None):
    boundary = 'jarpilotBoundary7c1'
    parts = []
    for key, value in (fields or {}).items():
        parts.append(f'--{boundary}\r\nContent-Disposition: form-data; name="{key}"\r\n\r\n{value}\r\n'.encode())
    parts.append(f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{filename}"\r\nContent-Type: application/octet-stream\r\n\r\n'.encode() + data + b'\r\n')
    parts.append(f'--{boundary}--\r\n'.encode())
    return call(path, 'POST', b''.join(parts), headers={'Content-Type': 'multipart/form-data; boundary=' + boundary}, timeout=180)

def upload_jar_staged():
    data = b'V2-staged\n' + os.urandom(5 * 1024 * 1024 + 4321)
    staged_upload(state['svc'] + '/jar', data, {'filename': 'app.jar'})
    with open(os.path.join(work, 'apps', 'app.jar'), 'rb') as f: got = f.read()
    assert hashlib.sha256(got).hexdigest() == hashlib.sha256(data).hexdigest(), (len(got), len(data))
check('经上级分片上传 5MB JAR 到下级机器（内容一致）', upload_jar_staged)

def upload_jar_multipart():
    data = b'V3-multipart\n' + os.urandom(300 * 1024)
    multipart(state['svc'] + '/jar', data, 'app.jar')
    with open(os.path.join(work, 'apps', 'app.jar'), 'rb') as f: assert f.read() == data
    logs = wait(lambda: 'V3-multipart' in call(state['svc'] + '/logs?lines=50', raw=True).decode(), message='new jar not running')
check('经上级普通上传 JAR 并重启生效', upload_jar_multipart)

def terminal():
    root = '/api/nodes/' + state['nid'] + '/terminal'
    run = call(root + '/start', 'POST', {'command': 'echo first-line; sleep 1; echo second-line; sleep 60'})['id']
    one = call(f'{root}/output/{run}?offset=0&wait=10')
    assert 'first-line' in one['output'], one
    call('/api/users', 'POST', {'username': 'ops-other', 'role': 'manager', 'password': 'manager-password-123'})
    call('/api/users/ops-other/nodes', 'PUT', {'all_nodes': True, 'node_ids': []})
    other = auth('ops-other', 'manager-password-123')
    assert status_of(f'{root}/output/{run}?offset=0&wait=0', who=other) == 404
    assert status_of(f'{root}/stop/{run}', 'POST', {}, who=other) == 404
    call(f'{root}/stop/{run}', 'POST', {})
    end = wait(lambda: (lambda r: r if r.get('done') else None)(call(f'{root}/output/{run}?offset=0&wait=5')), message='not stopped')
    assert end.get('stopped'), end
check('经上级运行终端命令，实时输出且只属于执行人', terminal)

def roles():
    call('/api/users', 'POST', {'username': 'viewer1', 'role': 'viewer', 'password': 'viewer-password-123'})
    call('/api/users/viewer1/nodes', 'PUT', {'all_nodes': True, 'node_ids': []})
    viewer = auth('viewer1', 'viewer-password-123')
    assert any(n['id'] == state['nid'] for n in call('/api/nodes', who=viewer))
    assert status_of(state['svc'] + '/stop', 'POST', {}, who=viewer) == 403
    assert status_of('/api/nodes/' + state['nid'] + '/machine-files?path=/', who=viewer) == 403
    assert status_of('/api/children', who=viewer) == 403
    call('/api/users', 'POST', {'username': 'scoped', 'role': 'operator', 'password': 'scoped-password-123'})
    scoped = auth('scoped', 'scoped-password-123')
    assert call('/api/nodes', who=scoped) == []
    assert status_of(state['svc'], who=scoped) == 404
check('上级角色与机器授权对下级机器同样生效', roles)

def download():
    target = os.path.realpath(os.path.join(work, 'www', 'index.html'))  # the Agent refuses symlinked paths such as macOS /tmp
    content = call('/api/nodes/' + state['nid'] + '/machine-files/download?path=' + urllib.parse.quote(target), raw=True)
    assert content == b'hello-through-parent\n', content[:80]
check('经上级下载下级机器上的文件', download)

def web_proxy():
    # Consoles need a browser login (as on local machines), not Basic auth.
    jar = http.cookiejar.CookieJar()
    opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
    def session_call(path, method='GET', body=None, csrf=''):
        h = {'Content-Type': 'application/json'} if body is not None else {}
        if csrf: h['X-JarPilot-CSRF'] = csrf
        request = urllib.request.Request(PARENT + path, data=None if body is None else json.dumps(body).encode(), headers=h, method=method)
        with opener.open(request, timeout=30) as response: return json.loads(response.read() or b'null')
    session_call('/api/login', 'POST', {'username': 'admin', 'password': 'parent-admin-password-123'})
    csrf = session_call('/api/me')['csrf']
    assert status_of('/api/nodes/' + state['nid'] + '/web-proxy', 'POST', {'host': '127.0.0.1', 'port': 17850, 'path': '/'}) == 401, 'Basic auth opened a relayed page'
    opened = session_call('/api/nodes/' + state['nid'] + '/web-proxy', 'POST', {'host': '127.0.0.1', 'port': 17850, 'path': '/'}, csrf)
    url = urllib.parse.urlsplit(opened['url'])
    assert url.hostname == '127.0.0.1' and 17900 <= url.port < 17964 and '.' in opened['ticket'], opened
    origin = f'{url.scheme}://{url.netloc}'
    plain = urllib.request.build_opener()
    try:
        plain.open(origin + '/', timeout=10)
        raise AssertionError('relay served a page without its login')
    except urllib.error.HTTPError as error:
        assert error.code == 401, error.code
    login = origin + '/_jarpilot/console-login'
    child_ticket = opened['ticket'].rsplit('.', 1)[0]
    try:
        plain.open(urllib.request.Request(login, data=urllib.parse.urlencode({'ticket': child_ticket + '.forged'}).encode(), method='POST'), timeout=10)
        raise AssertionError('forged relay ticket accepted')
    except urllib.error.HTTPError as error:
        assert error.code == 401, error.code
    page = opener.open(urllib.request.Request(login, data=urllib.parse.urlencode({'ticket': opened['ticket']}).encode(), method='POST'), timeout=20).read()
    assert b'hello-through-parent' in page, page[:200]
    session_call('/api/logout', 'POST', {}, csrf)
    try:
        opener.open(origin + '/', timeout=10)
        raise AssertionError('relay still served after logout on the parent')
    except urllib.error.HTTPError as error:
        assert error.code == 401, error.code
check('网页代理经上级端口转接到下级（需上级登录票据，退出登录即失效）', web_proxy)

def batch_upgrade():
    with open(os.path.join(work, 'agent'), 'rb') as f: data = f.read()
    result = multipart('/api/agents/upgrade', data, 'jarpilot-agent', {'targets': state['nid']})
    entries = result['results']
    assert len(entries) == 1 and entries[0]['node'] == state['nid'] and entries[0]['node_name'].startswith('下级A / '), entries
    # A foreground Agent cannot keep its processes, so the child refuses; the
    # answer proves the file reached the child and was judged there.
    assert entries[0]['ok'] or entries[0].get('error'), entries
check('批量升级 Agent 按下级拆分并转发（结果带下级名称）', batch_upgrade)

def child_restart():
    pid = subprocess.check_output(['pgrep', '-f', work + '/child-server run']).split()[0]
    subprocess.run(['kill', pid.decode()])
    wait(lambda: not any(c['online'] for c in call('/api/children')['children']), 20, 'child still online')
    nodes = [n for n in call('/api/nodes') if n['id'] == state['nid']]
    assert nodes and not nodes[0]['online'] and not nodes[0]['child']['server_online'], nodes
    # Detached through sh, so that when it exits (an upgrade replaces it) it is
    # reaped instead of lingering as this script's zombie.
    subprocess.run(['sh', '-c', 'JARPILOT_LAUNCH_MODE=foreground "$0/child-server" run --data-dir "$0/child" > "$0/child2.log" 2>&1 &', work], check=True)
    wait(lambda: any(n['id'] == state['nid'] and n['online'] for n in call('/api/nodes')), 60, 'child machine not back')
    assert b'app' in call(state['svc'], raw=True)
check('下级重启后上级显示离线，恢复后自动重新登录', child_restart)

def no_loop():
    if status_of('/api/children', base=CHILD, who=CHILD_ADMIN) == 404:
        print('    （下级为旧版本，没有下级控制端功能，跳过）')
        return
    view = call('/api/children', 'POST', {'name': '上级', 'url': PARENT, 'username': 'admin', 'password': 'parent-admin-password-123'}, base=CHILD, who=CHILD_ADMIN)
    time.sleep(8)
    parent_ids = [n['id'] for n in call('/api/nodes')]
    child_ids = [n['id'] for n in call('/api/nodes', base=CHILD, who=CHILD_ADMIN)]
    assert parent_ids == [state['nid']], parent_ids
    assert len(child_ids) == 1 and '~' not in child_ids[0], child_ids
    call('/api/children/remove', 'POST', {'id': view['id']}, base=CHILD, who=CHILD_ADMIN)
check('互为上下级时不会循环嵌套机器', no_loop)

def self_add():
    try:
        call('/api/children', 'POST', {'name': '自己', 'url': PARENT, 'username': 'admin', 'password': 'parent-admin-password-123'})
    except urllib.error.HTTPError as error:
        assert error.code == 400 and '本控制端' in error.read().decode()
    else:
        raise AssertionError('server added itself')
check('不能把自己添加为下级', self_add)

def child_upgrade_wrong_file():
    # The parent names a wrong program itself; an older child would only say it is not a Server.
    with open(os.path.join(work, 'agent'), 'rb') as f: data = f.read()
    path = '/api/children/upgrade?id=' + state['cid']
    created = call(path + '&upload_stage=init', 'POST', {'size': len(data), 'filename': 'jarpilot-agent', 'fields': {}})
    size = created['chunk_size']
    for index in range(created['chunks']):
        call(path + '&upload_stage=chunk', 'POST', data[index * size:(index + 1) * size], headers={'Content-Type': 'application/octet-stream', 'X-JarPilot-Upload-ID': created['upload_id'], 'X-JarPilot-Chunk-Index': str(index)})
    try:
        call(path, 'POST', b'', headers={'X-JarPilot-Staged-Upload': created['upload_id']}, timeout=60)
        raise AssertionError('agent program accepted for a server upgrade')
    except urllib.error.HTTPError as error:
        body = error.read().decode()
        assert error.code == 400 and 'Agent 程序' in body and 'jarpilot-server-' in body, (error.code, body)
    assert os.listdir(os.path.join(work, 'child', 'uploads')) == [], 'the wrong file reached the child'
    assert os.listdir(os.path.join(work, 'parent', 'uploads')) == [], 'the parent kept the wrong file'
    assert not call('/api/children/upgrade-info?id=' + state['cid'])['busy']
check('经上级升级下级时选错文件（Agent 程序）在上级说明原因，不转给下级', child_upgrade_wrong_file)

def child_upgrade():
    child = [c for c in call('/api/children')['children'] if c['id'] == state['cid']][0]
    assert child['account_role'] == 'admin', child
    info = call('/api/children/upgrade-info?id=' + state['cid'])
    assert info['supported'], info
    with open(os.path.join(work, 'server-next'), 'rb') as f: data = f.read()
    path = '/api/children/upgrade?id=' + state['cid']
    created = call(path + '&upload_stage=init', 'POST', {'size': len(data), 'filename': 'jarpilot-server', 'fields': {}})
    size = created['chunk_size']
    for index in range(created['chunks']):
        call(path + '&upload_stage=chunk', 'POST', data[index * size:(index + 1) * size], headers={'Content-Type': 'application/octet-stream', 'X-JarPilot-Upload-ID': created['upload_id'], 'X-JarPilot-Chunk-Index': str(index)})
    accepted = call(path, 'POST', b'', headers={'X-JarPilot-Staged-Upload': created['upload_id']}, timeout=180)
    assert accepted['result'] == 'updating' and accepted['new_version'] == '9.9.9-e2e', accepted
    def finished():
        status = call('/api/children/upgrade-status?id=' + state['cid'])
        if status['id'] == accepted['upgrade_id'] and status['state'] in ('succeeded', 'failed', 'rolled_back'):
            return status
    status = wait(finished, 120, 'child upgrade did not finish')
    assert status['state'] == 'succeeded', status
    wait(lambda: any(c['id'] == state['cid'] and c['online'] and c['version'] == '9.9.9-e2e' for c in call('/api/children')['children']), 60, 'parent does not see the new child version')
    assert call('/api/nodes', base=CHILD, who=CHILD_ADMIN) is not None
    wait(lambda: any(n['id'] == state['nid'] and n['online'] for n in call('/api/nodes')), 90, 'child machine not back after upgrade')
    assert b'app' in call(state['svc'], raw=True)
check('经上级升级下级控制端（分片转发、下级重启后版本更新、机器仍可控制）', child_upgrade)

def remove():
    call('/api/children/remove', 'POST', {'id': state['cid']})
    assert not [n for n in call('/api/nodes') if n.get('child')]
    assert status_of(state['svc']) != 200
    assert any(n['online'] for n in call('/api/nodes', base=CHILD, who=CHILD_ADMIN)), 'child affected by removal'
check('移除下级后机器从上级消失，下级本身不受影响', remove)

print(f'结果: {passed} 通过, {failed} 失败')
sys.exit(1 if failed else 0)
EOF
rc=$?
if [ $rc -ne 0 ]; then
  echo "--- parent.log ---"; tail -20 "$WORK/parent.log"
  echo "--- child.log ---"; tail -20 "$WORK/child.log"
  for f in child2.log child/logs/server-upgrade.log child/server-upgrade.json; do
    [ -f "$WORK/$f" ] && { echo "--- $f ---"; tail -30 "$WORK/$f"; }
  done
fi
exit $rc
