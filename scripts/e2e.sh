#!/usr/bin/env bash
# 一键端到端联调：本机起 server + 反向/正向各一个 agent（macOS/Linux）
# 用法: ./scripts/e2e.sh   （需已安装 go1.20.14，见 build.sh）
set -u
cd "$(dirname "$0")/.."

GO=${GO:-go1.20.14}
command -v "$GO" >/dev/null 2>&1 || GO="$HOME/go/bin/go1.20.14"

WORK=$(mktemp -d /tmp/jarpilot-e2e.XXXXXX)
export CURL_HOME="$WORK"
export JARPILOT_E2E_USERPASS="admin:e2e-admin-password-123"
printf 'user = "admin:e2e-admin-password-123"\n' > "$WORK/.curlrc"
PORT=17799
BASE="http://127.0.0.1:$PORT"
PASS=0; FAIL=0

say()  { printf '%s\n' "$*"; }
ok()   { PASS=$((PASS+1)); say "  ✓ $1"; }
bad()  { FAIL=$((FAIL+1)); say "  ✗ $1"; }
check() { # check <desc> <cmd...>：命令输出含 EXPECT= 前缀比对
  local desc=$1; shift
  if "$@" >/dev/null 2>&1; then ok "$desc"; else bad "$desc"; fi
}
expect_contains() { # expect_contains <desc> <needle> <cmd...>
  local desc=$1 needle=$2; shift 2
  local out; out=$("$@" 2>/dev/null)
  if printf '%s' "$out" | grep -q "$needle"; then ok "$desc"; else bad "${desc}（got: ${out:0:120}）"; fi
}

cleanup() {
  pkill -TERM -f "$WORK" 2>/dev/null
  sleep 1
  rm -rf "$WORK"
}
trap cleanup EXIT

say "== 构建 =="
# E2E_SERVER_BIN / E2E_AGENT_BIN run prebuilt binaries instead, e.g. an older
# release against the current one to check mixed-version compatibility.
if [ -n "${E2E_SERVER_BIN:-}" ]; then cp "$E2E_SERVER_BIN" "$WORK/server"; else "$GO" build -o "$WORK/server" ./cmd/jarpilot-server || { say "构建失败"; exit 1; }; fi
if [ -n "${E2E_AGENT_BIN:-}" ]; then cp "$E2E_AGENT_BIN" "$WORK/agent"; else "$GO" build -o "$WORK/agent" ./cmd/jarpilot-agent || { say "构建失败"; exit 1; }; fi
say "server: $("$WORK/server" --version 2>/dev/null)  agent: $("$WORK/agent" --version 2>/dev/null)"

# Upgrades leave files next to the program; each start keeps the latest 15.
for name in server agent; do
  for i in $(seq 10 27); do
    touch -t "2601${i}1200" "$WORK/$name.upgrade-helper-000000000000000000000000000000$i" "$WORK/$name.old-000000000000000000000000000000$i"
  done
  touch -t 202601101200 "$WORK/$name.new-00000000000000000000000000000010"
done

say "== 启动 server + 2 agents =="
mkdir -p "$WORK/sd" "$WORK/a1/services" "$WORK/a2/services" "$WORK/apps1" "$WORK/apps2"
printf 'listen_addr: 127.0.0.1:%s\nbase_path: /jarpilot\ntoken: e2etok\nui_password: e2e-admin-password-123\ndial_agents: [127.0.0.1:17720]\n' "$PORT" > "$WORK/sd/server.yaml"
printf 'listen_addr: 127.0.0.1:17717\nserver_url: ws://127.0.0.1:%s/jarpilot\ntoken: e2etok\nnode_name: e2e-n1\n' "$PORT" > "$WORK/a1/agent.yaml"
printf 'listen_addr: 127.0.0.1:17718\ncontrol_listen: 127.0.0.1:17720\ncontrol_allow: [127.0.0.1]\nrelay_allow: [127.0.0.1:17721]\ntoken: e2etok\nnode_name: e2e-n2\n' > "$WORK/a2/agent.yaml"
# 可选：同时验证正向 TLS（需要 openssl），文件仍复用同一控制连接。
if [ "${E2E_TLS:-0}" = "1" ]; then
  openssl req -x509 -newkey rsa:2048 -nodes -keyout "$WORK/tls.key" -out "$WORK/tls.crt" \
    -days 1 -subj '/CN=127.0.0.1' -addext 'subjectAltName=IP:127.0.0.1' >/dev/null 2>&1 || exit 1
  printf 'dial_tls: true\ndial_tls_ca_file: %s/tls.crt\n' "$WORK" >> "$WORK/sd/server.yaml"
  printf 'control_tls_cert_file: %s/tls.crt\ncontrol_tls_key_file: %s/tls.key\n' "$WORK" "$WORK" >> "$WORK/a2/agent.yaml"
fi
for i in 1 2; do
  cat > "$WORK/a$i/services/app.yaml" <<EOF
name: app
jar: $WORK/apps$i/app.jar
exec: ["/bin/sh", "-c", "env | grep '^JARPILOT_E2E_ENV='; cat $WORK/apps$i/app.jar; sleep 300"]
auto_start: false
restart:
  enabled: true
  backoff_seconds: 1
EOF
  echo "V1-node$i" > "$WORK/apps$i/app.jar"
done
"$WORK/server" run --data-dir "$WORK/sd" > "$WORK/server.log" 2>&1 &
"$WORK/agent" run --data-dir "$WORK/a1" > "$WORK/a1.log" 2>&1 &
"$WORK/agent" run --data-dir "$WORK/a2" > "$WORK/a2.log" 2>&1 &

for i in $(seq 1 20); do
  n=$(curl -s "$BASE/api/nodes" | grep -o '"online":true' | wc -l | tr -d ' ')
  [ "$n" = "2" ] && break
  sleep 1
done

say "== 断言 =="
expect_contains "两个节点在线" '"online":true.*"online":true' sh -c "curl -s $BASE/api/nodes | tr -d '\n'"
expect_contains "正向和反向控制连接已协商应用层加密" '"encrypted_control":true.*"encrypted_control":true' sh -c "curl -s $BASE/api/nodes | tr -d '\n'"
expect_contains "带 /jarpilot 前缀访问控制台 API" '"online":true' curl -s "$BASE/jarpilot/api/nodes"

N1=$(curl -s "$BASE/api/nodes" | python3 -c "import json,sys;ns=json.load(sys.stdin);print([n['id'] for n in ns if n['name']=='e2e-n1'][0])")
N2=$(curl -s "$BASE/api/nodes" | python3 -c "import json,sys;ns=json.load(sys.stdin);print([n['id'] for n in ns if n['name']=='e2e-n2'][0])")
check "按账号授权机器：默认隐藏、授权后仅显示目标节点、拒绝直接访问其他节点" python3 - "$BASE" "$N1" "$N2" <<'EOF'
import base64,json,sys,urllib.request,urllib.error
base,allowed,hidden=sys.argv[1:]
def call(path,user,password,method='GET',body=None):
    headers={'Authorization':'Basic '+base64.b64encode((user+':'+password).encode()).decode()}
    if body is not None: headers['Content-Type']='application/json'
    request=urllib.request.Request(base+path,data=None if body is None else json.dumps(body).encode(),headers=headers,method=method)
    with urllib.request.urlopen(request,timeout=20) as response: return json.load(response)
call('/api/users','admin','e2e-admin-password-123','POST',{'username':'scoped-e2e','role':'developer','password':'scoped-password-123'})
assert call('/api/nodes','scoped-e2e','scoped-password-123')==[]
call('/api/users/scoped-e2e/nodes','admin','e2e-admin-password-123','PUT',{'all_nodes':False,'node_ids':[allowed]})
assert [node['id'] for node in call('/api/nodes','scoped-e2e','scoped-password-123')]==[allowed]
try: call('/api/nodes/'+hidden+'/sysinfo','scoped-e2e','scoped-password-123')
except urllib.error.HTTPError as error: assert error.code==404
else: raise AssertionError('hidden node remained accessible')
try: call('/api/nodes/'+allowed+'/terminal','scoped-e2e','scoped-password-123','POST',{'command':'echo unauthorized'})
except urllib.error.HTTPError as error: assert error.code==403
else: raise AssertionError('developer executed terminal command')
EOF
# Mixed-version runs skip this: an older Server or Agent keeps every file.
if [ -z "${E2E_SERVER_BIN:-}${E2E_AGENT_BIN:-}" ]; then
  check "启动时只保留最近 15 次升级的残留文件，旧版备份不动" sh -c 'for p in server agent; do
    [ "$(ls "$1/$p".upgrade-helper-* | wc -l)" -eq 15 ] && [ ! -e "$1/$p.upgrade-helper-00000000000000000000000000000012" ] && [ -e "$1/$p.upgrade-helper-00000000000000000000000000000013" ] &&
    [ ! -e "$1/$p.new-00000000000000000000000000000010" ] && [ "$(ls "$1/$p".old-* | wc -l)" -eq 18 ] || exit 1; done' sh "$WORK"
fi
B1="$BASE/api/nodes/$N1/services/app"
B2="$BASE/api/nodes/$N2/services/app"
expect_contains "正向拨号可立即刷新连接" '"result":"reconnecting"' curl -s -X POST "$BASE/api/dial/reconnect" -d '{"endpoint":"127.0.0.1:17720"}'
for i in $(seq 1 20); do
  if curl -s "$BASE/api/nodes" | grep -q '"name":"e2e-n2".*"online":true'; then break; fi
  sleep 1
done
expect_contains "刷新连接后正向节点重新上线" '"name":"e2e-n2".*"online":true' curl -s "$BASE/api/nodes"
expect_contains "管理员经反向 Agent 执行终端命令" 'jarpilot-terminal-reverse' curl -s -X POST "$BASE/api/nodes/$N1/terminal" -d '{"command":"echo jarpilot-terminal-reverse","timeout_seconds":10}'
expect_contains "管理员经正向 Agent 执行终端命令" 'jarpilot-terminal-forward' curl -s -X POST "$BASE/api/nodes/$N2/terminal" -d '{"command":"echo jarpilot-terminal-forward","timeout_seconds":10}'
# Mixed-version runs skip this: an older Server or Agent answers at the end.
if [ -z "${E2E_SERVER_BIN:-}${E2E_AGENT_BIN:-}" ]; then
  check "终端命令实时返回输出，可停止且只属于执行它的账号" python3 - "$BASE" "$N1" "$N2" <<'EOF'
import base64,json,sys,time,urllib.error,urllib.request
base,nodes=sys.argv[1],sys.argv[2:]
def call(path,method='GET',body=None,user='admin',password='e2e-admin-password-123'):
    request=urllib.request.Request(base+path,method=method,data=None if body is None else json.dumps(body).encode(),headers={'Authorization':'Basic '+base64.b64encode((user+':'+password).encode()).decode(),'Content-Type':'application/json'})
    with urllib.request.urlopen(request,timeout=40) as response: return json.load(response)
def refused(statuses,*args,**kwargs):
    try: call(*args,**kwargs)
    except urllib.error.HTTPError as error: assert error.code in statuses,(args,error.code)
    else: raise AssertionError(('accepted',args))
for node in nodes:
    root='/api/nodes/'+node+'/terminal'
    began=time.time()
    run=call(root+'/start','POST',{'command':'echo first; sleep 1; echo second; sleep 300'})['id']
    read=lambda offset: call(f'{root}/output/{run}?offset={offset}&wait=10')
    one=read(0); assert one['output']=='first\n' and not one.get('done'),one
    two=read(one['offset']); assert two['output']=='second\n' and not two.get('done'),two
    assert time.time()-began<20,'output was held back'
    # the developer account only sees one of the two machines
    refused((403,404),f'{root}/output/{run}?offset=0&wait=0',user='scoped-e2e',password='scoped-password-123')
    refused((403,404),f'{root}/stop/{run}','POST',{},user='scoped-e2e',password='scoped-password-123')
    refused((404,),f'{root}/output/{"0"*32}?offset=0&wait=0')
    call(f'{root}/stop/{run}','POST',{})
    for _ in range(10):
        end=read(two['offset'])
        if end.get('done'): break
    assert end.get('done') and end.get('stopped'),end
EOF
fi
if [ -z "${E2E_SERVER_BIN:-}${E2E_AGENT_BIN:-}" ]; then
  # Whether Docker is installed depends on the machine running this.
  expect_contains "反向 Agent 报告容器环境" '"available":' curl -s "$BASE/api/nodes/$N1/containers"
  expect_contains "正向 Agent 报告容器环境" '"available":' curl -s "$BASE/api/nodes/$N2/containers"
  expect_contains "容器部署拒绝无效配置" 'error' curl -s -X POST "$BASE/api/nodes/$N1/containers" -d '{"source":{"type":"local"},"fields":{"spec":{"name":"c1","container":{"image":"--privileged"}}}}'
  expect_contains "容器不能经普通接口登记" 'error' curl -s -X POST "$BASE/api/nodes/$N1/services" -d '{"name":"c1","kind":"container","container":{"image":"web:1"}}'
fi
expect_contains "正向与反向 Agent 支持机器环境变量" '"machine_env":true.*"machine_env":true' sh -c "curl -s $BASE/api/nodes | tr -d '\n'"
expect_contains "反向 Agent 可离线读取系统时间与时区" '"utc_ms":.*"time_zone":' curl -s "$BASE/api/nodes/$N1/system-time"
expect_contains "正向 Agent 可离线读取系统时间与时区" '"utc_ms":.*"time_zone":' curl -s "$BASE/api/nodes/$N2/system-time"
# Mixed-version runs skip this: 0.63.1 neither reports these values nor adds the clock offset.
if [ -z "${E2E_SERVER_BIN:-}${E2E_AGENT_BIN:-}" ]; then
  check "机器与控制端上报负载、挂载点、时间差和进程内存" python3 - "$BASE" "$N1" "$N2" <<'EOF'
import base64,json,sys,urllib.request
base,nodes=sys.argv[1],sys.argv[2:]
def call(path):
    request=urllib.request.Request(base+path,headers={'Authorization':'Basic '+base64.b64encode(b'admin:e2e-admin-password-123').decode()})
    with urllib.request.urlopen(request,timeout=20) as response: return json.load(response)
for node in nodes:
    info=call('/api/nodes/'+node+'/sysinfo')
    assert len(info['load'])==3 and info['mounts'] and abs(info['clock_offset_ms'])<2000, info
    assert all(m['path'] and m['total']>=m['used'] for m in info['mounts']), info
server=call('/api/server/info')
assert server['process_mem']>1<<20 and len(server['sysinfo']['load'])==3 and server['online_users']>=0 and 'tls_expires_at' not in server, server
EOF
fi
ENV_REV1=$(curl -s "$BASE/api/nodes/$N1/machine-env" | python3 -c 'import json,sys; print(json.load(sys.stdin)["revision"])')
ENV_REV2=$(curl -s "$BASE/api/nodes/$N2/machine-env" | python3 -c 'import json,sys; print(json.load(sys.stdin)["revision"])')
expect_contains "设置反向 Agent 机器环境变量" '"revision"' curl -s -X PUT "$BASE/api/nodes/$N1/machine-env" -d "{\"values\":{\"JARPILOT_E2E_ENV\":\"from-node-1\"},\"expected\":\"$ENV_REV1\"}"
expect_contains "设置正向 Agent 机器环境变量" '"revision"' curl -s -X PUT "$BASE/api/nodes/$N2/machine-env" -d "{\"values\":{\"JARPILOT_E2E_ENV\":\"from-node-2\"},\"expected\":\"$ENV_REV2\"}"

# Nacos official-package shape: both reverse and forward agents install an
# isolated managed service without starting the fixture's placeholder JAR.
python3 - "$WORK/nacos-server.zip" <<'EOF'
import sys, zipfile
with zipfile.ZipFile(sys.argv[1], 'w') as archive:
    archive.writestr('nacos/target/nacos-server.jar', b'fixture jar')
    archive.writestr('nacos/bin/startup.sh', 'export MODE="cluster"\n')
    archive.writestr('nacos/conf/application.properties', 'server.port=8848\n')
    archive.writestr('nacos/conf/nacos-logback.xml', '<xml/>')
EOF
expect_contains "反向节点离线部署 Nacos 2.x" '"result":"installed"' curl -s -X POST "$BASE/api/nodes/$N1/nacos" -F 'name=nacos-v2' -F 'major=2' -F 'port=17748' -F 'memory_mb=512' -F "file=@$WORK/nacos-server.zip"
expect_contains "正向节点离线部署 Nacos 3.x" '"result":"installed"' curl -s -X POST "$BASE/api/nodes/$N2/nacos" -F 'name=nacos-v3' -F 'major=3' -F 'port=17748' -F 'memory_mb=512' -F "file=@$WORK/nacos-server.zip"
expect_contains "Nacos 注册为受管服务" '"kind":"nacos"' curl -s "$BASE/api/nodes/$N1/services/nacos-v2"
check "Nacos 3.x 自动生成鉴权密钥" python3 - "$WORK/a2/apps/nacos-v3/nacos/conf/application.properties" <<'EOF'
import pathlib, sys
text = pathlib.Path(sys.argv[1]).read_text()
assert 'nacos.plugin.auth.nacos.token.secret.key=' in text
assert 'nacos.core.auth.server.identity.value=' in text
EOF

# A local mock Nacos API verifies both authenticated API dialects through the
# real reverse-WebSocket and forward-TCP JarPilot control paths.
cat > "$WORK/nacos_api.py" <<'PY'
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import urlsplit, parse_qs
import json
class Handler(BaseHTTPRequestHandler):
    def log_message(self, *_): pass
    def answer(self, data):
        payload = json.dumps(data).encode()
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)
    def serve_api(self):
        parsed = urlsplit(self.path)
        if parsed.path.endswith('/auth/login') or parsed.path.endswith('/auth/user/login'):
            self.answer({'accessToken':'mock-token'})
            return
        if parsed.path.startswith('/nacos/v3/'):
            assert self.headers.get('Authorization') == 'Bearer mock-token'
        else:
            assert parse_qs(parsed.query).get('accessToken') == ['mock-token']
        if parsed.path.endswith('/namespace/list'):
            self.answer({'code':0,'data':[{'namespace':'public','namespaceShowName':'public','configCount':1}]})
        elif parsed.path.endswith('/cs/config/list') or parsed.path == '/nacos/v1/cs/configs':
            page = {'totalCount':1,'pageNumber':1,'pageItems':[{'dataId':'app.yml','groupName':'DEFAULT_GROUP','type':'yaml'}]}
            self.answer({'code':0,'data':page} if parsed.path.startswith('/nacos/v3/') else page)
        elif parsed.path.endswith('/cs/config') and self.command == 'GET':
            self.answer({'code':0,'data':{'content':'a: 1','type':'yaml'}})
        else:
            self.answer({'code':0,'data':True})
    do_GET = serve_api
    do_POST = serve_api
    do_PUT = serve_api
    do_DELETE = serve_api
HTTPServer(('127.0.0.1',17748),Handler).serve_forever()
PY
python3 "$WORK/nacos_api.py" > "$WORK/nacos_api.log" 2>&1 &
for i in $(seq 1 20); do
  curl -s -X POST "http://127.0.0.1:17748/nacos/v3/auth/user/login" -d 'username=nacos&password=secret' >/dev/null 2>&1 && break
  sleep 1
done
expect_contains "Nacos 2.x 鉴权后读取命名空间" '"id":"public"' curl -s -X POST "$BASE/api/nodes/$N1/services/nacos-v2/nacos" -d '{"op":"namespaces","major":2,"port":17748,"username":"nacos","password":"secret"}'
expect_contains "Nacos 3.x 鉴权后读取配置列表" '"data_id":"app.yml"' curl -s -X POST "$BASE/api/nodes/$N2/services/nacos-v3/nacos" -d '{"op":"configs","major":3,"port":17748,"username":"nacos","password":"secret","namespace_id":"public","page_no":1,"page_size":50}'
expect_contains "Nacos 3.x 发布配置" '"result":"ok"' curl -s -X POST "$BASE/api/nodes/$N2/services/nacos-v3/nacos" -d '{"op":"config_publish","major":3,"port":17748,"username":"nacos","password":"secret","namespace_id":"public","group":"DEFAULT_GROUP","data_id":"app.yml","content":"a: 2","config_type":"yaml"}'

printf '#!/bin/sh\n[ "$1" = --version ] && echo mock v=1 && exit 0\nwhile :; do sleep 1; done\n' > "$WORK/fake-service-bin"
expect_contains "反向节点部署 Redis 缓存服务" '"result":"installed"' curl -s -X POST "$BASE/api/nodes/$N1/binary-service" -F 'name=cache-e2e' -F 'kind=redis' -F 'bind=127.0.0.1' -F 'port=6379' -F "file=@$WORK/fake-service-bin"
expect_contains "正向节点部署 MinIO 文件服务" '"result":"installed"' curl -s -X POST "$BASE/api/nodes/$N2/binary-service" -F 'name=minio-e2e' -F 'kind=minio' -F 'bind=127.0.0.1' -F 'port=9000' -F 'console_port=9001' -F "file=@$WORK/fake-service-bin"
expect_contains "反向节点部署 RustFS 文件服务" '"result":"installed"' curl -s -X POST "$BASE/api/nodes/$N1/binary-service" -F 'name=rustfs-e2e' -F 'kind=rustfs' -F 'bind=127.0.0.1' -F 'port=9002' -F 'console_port=9003' -F "file=@$WORK/fake-service-bin"
# Older Server/Agent binaries (E2E_*_BIN) only accept bare programs.
if curl -s "$BASE/api/nodes" | grep -q '"binary_packages":true'; then
  mkdir -p "$WORK/redis-pkg/redis-8/src" && cp "$WORK/fake-service-bin" "$WORK/redis-pkg/redis-8/src/redis-server" && chmod 755 "$WORK/redis-pkg/redis-8/src/redis-server"
  tar -czf "$WORK/redis-pkg.tar.gz" -C "$WORK/redis-pkg" redis-8
  expect_contains "正向节点从安装包部署 Redis" '"result":"installed"' curl -s -X POST "$BASE/api/nodes/$N2/binary-service" -F 'name=cache-pkg-e2e' -F 'kind=redis' -F 'bind=127.0.0.1' -F 'port=6381' -F "file=@$WORK/redis-pkg.tar.gz"
  mkdir -p "$WORK/redis-src/redis-8/src" && printf 'int main(void){}\n' > "$WORK/redis-src/redis-8/src/server.c"
  tar -czf "$WORK/redis-src.tar.gz" -C "$WORK/redis-src" redis-8
  expect_contains "Redis 源码包被拒绝并说明原因" '源码包' curl -s -X POST "$BASE/api/nodes/$N1/binary-service" -F 'name=cache-src-e2e' -F 'kind=redis' -F 'bind=127.0.0.1' -F 'port=6382' -F "file=@$WORK/redis-src.tar.gz"
  printf '#!/bin/sh\necho "$0: error while loading shared libraries: libjp-e2e.so.1: cannot open shared object file: No such file or directory" >&2\nexit 127\n' > "$WORK/unrunnable-bin"
  expect_contains "目标机器不能运行的程序在部署时被拒绝并说明原因" '缺少动态库 libjp-e2e.so.1' curl -s -X POST "$BASE/api/nodes/$N1/binary-service" -F 'name=cache-bad-e2e' -F 'kind=redis' -F 'bind=127.0.0.1' -F 'port=6383' -F "file=@$WORK/unrunnable-bin"
fi
if curl -s "$BASE/api/nodes" | grep -q '"remove_files":true'; then
  check "删除服务时按所选项删除文件，未选的保留" python3 - "$BASE" "$N2" "$WORK/a2" <<'EOF'
import base64,json,os,sys,urllib.request,urllib.error
base,node,home=sys.argv[1:]
def call(path,method='GET'):
    request=urllib.request.Request(base+path,headers={'Authorization':'Basic '+base64.b64encode(b'admin:e2e-admin-password-123').decode()},method=method)
    with urllib.request.urlopen(request,timeout=60) as response: return json.load(response)
service='/api/nodes/'+node+'/services/cache-pkg-e2e'
plan=call(service+'/remove-plan')
items={item['id']:item for item in plan['items']}
assert not items['program'].get('blocked') and items['program']['files']>0 and 'data-cache' in items, items
try: call(service+'?items=program&revision=stale','DELETE')
except urllib.error.HTTPError as error: assert error.code==502
else: raise AssertionError('stale plan was accepted')
assert os.path.isdir(home+'/apps/cache-pkg-e2e')
result=call(service+'?items=program&revision='+plan['revision'],'DELETE')
assert len(result['removed'])==1 and not result['failed'], result
assert not os.path.exists(home+'/apps/cache-pkg-e2e') and os.path.isdir(home+'/cache/cache-pkg-e2e') and not os.path.exists(home+'/services/cache-pkg-e2e.yaml')
EOF
fi
if curl -s "$BASE/api/nodes" | grep -q '"disk_mount":true'; then
  expect_contains "正向节点返回磁盘信息或不支持的原因" '"supported":' curl -s "$BASE/api/nodes/$N2/disks"
fi
expect_contains "文件服务已注册并保留类型" '"kind":"rustfs"' curl -s "$BASE/api/nodes/$N1/services/rustfs-e2e"

# JAR/JDK preflight reads class-file headers before a service is registered.
mkdir -p "$WORK/jdk11/bin"
printf '#!/bin/sh\necho "openjdk version \\"11.0.2\\"" >&2\n' > "$WORK/jdk11/bin/java"
chmod +x "$WORK/jdk11/bin/java"
python3 - "$WORK/apps1/java17.jar" <<'EOF'
import sys, zipfile
with zipfile.ZipFile(sys.argv[1], 'w') as jar:
    jar.writestr('org/springframework/boot/loader/launch/JarLauncher.class', b'\xca\xfe\xba\xbe\0\0\0\x3d')
EOF
expect_contains "JAR/JDK 预检识别 Java 17 与 Java 11 不兼容" '"compatible":false' curl -s -X POST "$BASE/api/nodes/$N1/jar-preflight" -d "{\"name\":\"probe\",\"jar\":\"$WORK/apps1/java17.jar\",\"java_home\":\"$WORK/jdk11\"}"

if python3 - "$BASE" "$N1" "$N2" <<'EOF'
import base64, json, os, sys, time, urllib.request
base, first, second = sys.argv[1:]
auth = base64.b64encode(os.environ['JARPILOT_E2E_USERPASS'].encode()).decode()
for _ in range(40):
    request = urllib.request.Request(base + '/api/nodes', headers={'Authorization': 'Basic ' + auth})
    with urllib.request.urlopen(request, timeout=3) as response:
        nodes = {node['id']: node for node in json.load(response)}
    if all(nodes.get(node_id, {}).get('latency_probe') and nodes[node_id].get('latency_ms', 0) > 0 for node_id in (first, second)):
        break
    time.sleep(.1)
else:
    sys.exit('latency missing for reverse or forward node')
EOF
then
  ok "正向与反向节点均显示控制连接延迟"
else
  bad "正向与反向节点连接延迟"
fi

# 正向节点没有 server_url；文件大于两个分块，只能使用现有 TCP 连接完成。
python3 -c 'import sys; sys.stdout.buffer.write(bytes(range(256))*4096)' > "$WORK/large.bin"
expect_contains "正向 TCP 多块上传（无 server_url）" '"result":"ok"' curl -s -F "path=large.bin" -F "file=@$WORK/large.bin" "$B2/file"
check "正向上传字节完全一致" cmp "$WORK/large.bin" "$WORK/apps2/large.bin"

expect_contains "启动服务" '"result":"ok"' curl -s -X POST "$B1/start"
sleep 1
expect_contains "服务 running" '"state":"running"' curl -s "$BASE/api/nodes/$N1/services"
expect_contains "读取日志" 'V1-node1' curl -s "$B1/logs?lines=5"
expect_contains "反向 Agent 机器环境变量进入受管服务" 'JARPILOT_E2E_ENV=from-node-1' curl -s "$B1/logs?lines=10"

if python3 scripts/test-dependency-e2e.py "$BASE" "$N1"; then
  ok "服务启动依赖：先启动 B，再启动 A，B 已运行时不重启"
else
  bad "服务启动依赖联调"
fi

# 崩溃拉起
PID=$(curl -s "$BASE/api/nodes/$N1/services" | python3 -c "import json,sys;print([s.get('pid',0) for s in json.load(sys.stdin) if s['name']=='app'][0])")
kill -9 "$PID" 2>/dev/null; sleep 3
expect_contains "崩溃自动拉起" '"restarts":1' curl -s "$BASE/api/nodes/$N1/services"

# 文件读写与安全
expect_contains "写配置文件" '"result":"ok"' curl -s -X POST "$B1/files/write" -d '{"path":"app.yml","content":"k: v"}'
expect_contains "读配置文件" 'k: v' curl -s -X POST "$B1/files/read" -d '{"path":"app.yml"}'
expect_contains "路径穿越被拒" '错误\|非法\|error' curl -s -X POST "$B1/files/read" -d '{"path":"../agent.yaml"}'
expect_contains "反向节点创建服务文件夹" '"result":"ok"' curl -s -X POST "$B1/files/mkdir" -d '{"path":"configs"}'
expect_contains "反向节点移动配置文件" '"path":"configs/app.yml"' curl -s -X POST "$B1/files/move" -d '{"path":"app.yml","destination":"configs"}'
expect_contains "子目录文件可读取" 'k: v' curl -s -X POST "$B1/files/read" -d '{"path":"configs/app.yml"}'
expect_contains "移回服务根目录" '"path":"app.yml"' curl -s -X POST "$B1/files/move" -d '{"path":"configs/app.yml","destination":""}'
expect_contains "正向节点创建服务文件夹" '"result":"ok"' curl -s -X POST "$B2/files/mkdir" -d '{"path":"archive"}'
expect_contains "正向节点移动文件" '"path":"archive/large.bin"' curl -s -X POST "$B2/files/move" -d '{"path":"large.bin","destination":"archive"}'
check "正向节点移动后字节不变" cmp "$WORK/large.bin" "$WORK/apps2/archive/large.bin"

# 批量 jar 分发到两台：只在同一分组的机器之间，未分组的机器不一起部署
echo "V2-batch" > "$WORK/new.jar"
# 0.67.3 起由控制端检查分组；用旧控制端交叉测试时跳过
if [ -z "${E2E_SERVER_BIN:-}" ]; then
  expect_contains "未分组的机器不能同时部署" '未分组，不能同时部署到其它机器' sh -c "curl -s -F targets=$N2 -F file=@$WORK/new.jar '$B1/jar?restart=1'"
  check "未分组时两台都没换 JAR" sh -c "! grep -q V2-batch '$WORK/apps1/app.jar' && ! grep -q V2-batch '$WORK/apps2/app.jar'"
fi
E2E_GROUP=$(curl -s -X POST "$BASE/api/node-groups" -d '{"name":"e2e-批量"}' | python3 -c "import json,sys;print(json.load(sys.stdin)['group']['id'])")
expect_contains "节点1移入分组" '"result":"ok"' curl -s -X POST "$BASE/api/nodes/$N1/group" -d "{\"group_id\":\"$E2E_GROUP\"}"
if [ -z "${E2E_SERVER_BIN:-}" ]; then
  expect_contains "不同分组的机器不能同时部署" '只能同时部署到同一分组的机器' sh -c "curl -s -F targets=$N2 -F file=@$WORK/new.jar '$B1/jar?restart=1'"
fi
expect_contains "节点2移入同一分组" '"result":"ok"' curl -s -X POST "$BASE/api/nodes/$N2/group" -d "{\"group_id\":\"$E2E_GROUP\"}"
expect_contains "批量部署两台成功" '"ok":true.*"ok":true' sh -c "curl -s -F targets=$N2 -F file=@$WORK/new.jar '$B1/jar?restart=1' | tr -d '\n'"
sleep 1
expect_contains "节点1新版生效" 'V2-batch' cat "$WORK/apps1/app.jar"
expect_contains "节点2新版生效" 'V2-batch' cat "$WORK/apps2/app.jar"
expect_contains "删除批量分组，机器回到未分组" '"result":"ok"' curl -s -X POST "$BASE/api/node-groups/$E2E_GROUP/delete"
expect_contains "正向 Agent 机器环境变量进入受管服务" 'JARPILOT_E2E_ENV=from-node-2' curl -s "$B2/logs?lines=10"
expect_contains "历史版本产生" '"file":' curl -s "$B1/backups"
expect_contains "回滚成功" '"restored"' curl -s -X POST "$B1/rollback" -d '{}'

# zip 解压上传（前端目录）
python3 - "$WORK" <<'EOF'
import json,sys,urllib.request,zipfile,os
w=sys.argv[1]
z=os.path.join(w,'web.zip')
with zipfile.ZipFile(z,'w') as f:
    f.writestr('index.html','<h1>e2e</h1>')
    f.writestr('assets/a.js','1')
EOF
WEB="$WORK/webroot"
SPEC=$(curl -s "$B2" | python3 -c "
import json,sys
d=json.load(sys.stdin)['spec']; d['web_dirs']=['$WEB']; print(json.dumps(d))")
curl -s -X PUT "$B2" -d "$SPEC" > /dev/null
expect_contains "正向 TCP zip 解压到前端目录" '"extracted":2' curl -s -F "path=" -F "scope=web:0" -F "extract=1" -F "file=@$WORK/web.zip" "$B2/file"
expect_contains "前端文件列表" 'assets/a.js' curl -s "$B2/files?scope=web:0"

if python3 scripts/test-web-backup-e2e.py "$BASE" "$N1" "$N2" "$WORK"; then
  ok "前后端备份与回滚：双向连接、整目录恢复、单条删除、凭据撤销、业务文件及PID保留"
else
  bad "前端自动压缩备份联调"
fi

if python3 scripts/test-groups-tree-e2e.py "$BASE" "$N1" "$N2" "$WORK"; then
  ok "节点分组、机器排序与前端树：持久化、重置、跨组保护、空目录/深层目录、分页、路径边界"
else
  bad "节点分组与前端文件树联调"
fi

if python3 scripts/test-nginx-tree-e2e.py "$BASE" "$N1" "$N2" "$WORK"; then
  ok "反向代理配置树：nginx/crest、双向连接、空目录/深层/分页、嵌套文件操作与路径边界"
else
  bad "反向代理配置目录树联调"
fi

if python3 scripts/test-remote-web-e2e.py "$BASE" "$N1" "$N2" "$WORK"; then
  ok "跨机前端：A 服务关联 B 目录、备份/下载与解除关联后保留文件"
else
  bad "跨机前端目录联调"
fi

if command -v mysqld >/dev/null && command -v mysql >/dev/null && command -v redis-server >/dev/null && command -v redis-cli >/dev/null; then
  if python3 scripts/test-db-data-e2e.py "$BASE" "$N1" "$N2" "$WORK"; then
    ok "数据库可视化：真实 MySQL/Redis、双向连接、增删改查、精度/NULL、过期时间与并发保护"
  else
    bad "数据库可视化 MySQL/Redis 联调"
  fi
else
  say "  - 跳过数据库可视化联调（需要 mysqld/mysql/redis-server/redis-cli）"
fi

# No DM server is required here: verify the Agent accepts a Dameng connection
# and invokes the embedded driver rather than rejecting the database type.
expect_contains "达梦连接已登记" '"result":"ok"' curl -s -X POST "$BASE/api/nodes/$N1/db" -d '{"name":"dameng-e2e","type":"dm","host":"127.0.0.1","port":1,"user":"APP","db_name":"BUSINESS"}'
expect_contains "达梦连接出现在列表" '"type":"dm"' curl -s "$BASE/api/nodes/$N1/db"
expect_contains "达梦驱动已尝试连接" '"ok":false' curl -s -X POST "$BASE/api/nodes/$N1/db/dameng-e2e/ping" -d '{}'
# The same for PostgreSQL and SQL Server, and for the datasource of Nacos.
# Mixed-version runs skip this: 0.63.1 knows neither.
if [ -z "${E2E_SERVER_BIN:-}${E2E_AGENT_BIN:-}" ]; then
  for kind in postgresql sqlserver; do
    expect_contains "$kind 连接已登记" '"result":"ok"' curl -s -X POST "$BASE/api/nodes/$N1/db" -d "{\"name\":\"$kind-e2e\",\"type\":\"$kind\",\"host\":\"127.0.0.1\",\"port\":1,\"user\":\"app\",\"password\":\"p\"}"
    expect_contains "$kind 驱动已尝试连接" '"ok":false' curl -s -X POST "$BASE/api/nodes/$N1/db/$kind-e2e/ping" -d '{}'
  done
  check "Nacos 数据库设置：读取、拒绝缺插件、保存、还原，密码不外传" python3 - "$BASE" "$N1" "$WORK/a1/apps/nacos-v2/nacos/conf/application.properties" <<'EOF'
import base64,json,os,sys,urllib.error,urllib.request
base,node,path=sys.argv[1:]
def call(body,service='services/nacos-v2/'):
    request=urllib.request.Request(f'{base}/api/nodes/{node}/{service}nacos/database',method='POST',data=json.dumps(body).encode(),
        headers={'Authorization':'Basic '+base64.b64encode(b'admin:e2e-admin-password-123').decode(),'Content-Type':'application/json'})
    try:
        with urllib.request.urlopen(request,timeout=60) as response: return response.status,json.load(response)
    except urllib.error.HTTPError as error: return error.code,json.load(error)
original=open(path).read()
status,info=call({'op':'get','db':{'type':''}})
assert status==200 and info['db']['type']=='' and info['mode']=='cluster', info
mysql={'type':'mysql','host':'127.0.0.1','port':1,'name':'nacos','user':'u','password':'p,w'}
status,reply=call({'op':'set','db':{**mysql,'type':'dm'},'revision':info['revision']})
assert status==502 and '缺少' in reply['error'] and open(path).read()==original, reply
status,reply=call({'op':'set','db':mysql,'revision':'stale'})
assert status==502 and open(path).read()==original, reply
status,saved=call({'op':'set','db':mysql,'revision':info['revision']})
text=open(path).read()
assert status==200 and saved['password_set'] and 'p,w' not in json.dumps(saved) and 'db.password.0=p,w' in text and 'spring.datasource.platform=mysql' in text, (saved,text)
assert os.stat(path).st_mode&0o077==0 and open(path+'.bak').read()==original
status,test=call({'op':'test','db':{**mysql,'password':'','keep_password':True},'revision':saved['revision']})
assert status==200 and test['ok'] is False and test['error'], test
status,reply=call({'op':'set','db':{'type':''},'revision':saved['revision']})
assert status==502 and '集群' in reply['error'], reply
status,test=call({'op':'test','db':mysql},'')
assert status==200 and test['ok'] is False, test
open(path,'w').write(original)
EOF
fi

SPEC=$(curl -s "$B2" | python3 -c "import json,sys; s=json.load(sys.stdin)['spec']; s['web_dir_notes']={s['web_dirs'][0]:'site-main'}; print(json.dumps(s))")
curl -s -X PUT "$B2" -d "$SPEC" > /dev/null
expect_contains "前端目录备注出现在节点状态" 'site-main' curl -s "$BASE/api/nodes"
expect_contains "前端目录重命名并同步服务配置" 'webroot-renamed' curl -s -X POST "$B2/webdir/rename" -d '{"scope":"web:0","new_name":"webroot-renamed"}'
expect_contains "重命名后节点目录显示新名称" 'webroot-renamed' curl -s "$BASE/api/nodes"
expect_contains "重命名后前端目录备注仍在" 'site-main' curl -s "$BASE/api/nodes"
expect_contains "重命名后前端文件仍可读取" 'index.html' curl -s "$B2/files?scope=web:0"

# JDK 安装/删除
python3 - "$WORK" <<'EOF'
import sys,zipfile,os
w=sys.argv[1]
with zipfile.ZipFile(os.path.join(w,'jdk.zip'),'w') as f:
    f.writestr('jdk-x/bin/java','#!/bin/sh\necho j')
    keytool = zipfile.ZipInfo('jdk-x/bin/keytool')
    keytool.external_attr = 0o100755 << 16
    f.writestr(keytool, '#!/bin/sh\nread password\n[ "$password" = changeit ] || exit 7\nfor last; do :; done\nprintf imported >> "$last"\n')
    f.writestr('jdk-x/lib/security/cacerts', 'original')
EOF
expect_contains "正向 TCP JDK 安装" '"has_java":true' curl -s -F "name=jdkE" -F "file=@$WORK/jdk.zip" "$BASE/api/nodes/$N2/jdks"
expect_contains "JDK 列表" '"jdkE"' curl -s "$BASE/api/nodes/$N2/jdks"
if command -v openssl >/dev/null 2>&1; then
  if openssl req -x509 -newkey rsa:2048 -nodes -keyout "$WORK/e2e-cert.key" -out "$WORK/e2e-cert.crt" -days 1 -subj '/CN=jarpilot-e2e' >/dev/null 2>&1; then
    expect_contains "正向 TCP JDK CRT 导入" '"alias":"e2e-ca"' curl -s -F 'alias=e2e-ca' -F "file=@$WORK/e2e-cert.crt" "$BASE/api/nodes/$N2/jdks/jdkE/certs"
    expect_contains "JDK 列表显示手动导入证书" '"imported_certs":\[{"alias":"e2e-ca"' curl -s "$BASE/api/nodes/$N2/jdks"
    check "JDK 原信任库已备份且 CRT 已导入" python3 - "$WORK/a2/jdk/jdkE/lib/security" <<'EOF'
import pathlib,sys
root=pathlib.Path(sys.argv[1])
assert (root/'cacerts').read_bytes()==b'originalimported'
assert any(p.read_bytes()==b'original' for p in root.glob('.jarpilot-cacerts-*.bak'))
EOF
  fi
fi
expect_contains "JDK 删除" '"result":"ok"' curl -s -X DELETE "$BASE/api/nodes/$N2/jdks/jdkE"

# 配置导出
expect_contains "导出服务定义" '"name":"app"' curl -s "$BASE/api/nodes/$N1/export"

# Agent 自身日志
expect_contains "Agent 日志 tail" '"lines"' curl -s "$BASE/api/nodes/$N1/agentlog?lines=3"

# 审计
expect_contains "审计有记录" '"path":"/api/nodes/' curl -s "$BASE/api/audit?n=5"

# 日志清空通过真实控制通道执行，不删除正在写入的文件。
expect_contains "清空服务日志" '"result":"ok"' curl -s -X POST "$B1/logs/clear" -d '{}'
expect_contains "配置文件不能当作日志清空" '"error"' curl -s -X POST "$B1/logs/clear" -d '{"file":"app.yml"}'
expect_contains "配置内容保持完整" 'k: v' cat "$WORK/apps1/app.yml"
expect_contains "清空正向 Agent 日志" '"result":"ok"' curl -s -X POST "$BASE/api/nodes/$N2/agentlog/clear" -d '{}'
expect_contains "读取控制端日志" '"lines"' curl -s "$BASE/api/server/logs?lines=5"
expect_contains "清空控制端日志" '"result":"ok"' curl -s -X POST "$BASE/api/server/logs/clear" -d '{}'
expect_contains "清空不存在的升级日志不创建文件" '"result":"ok"' curl -s -X POST "$BASE/api/server/logs/clear" -d '{"file":"server-upgrade.log"}'
check "未创建空升级日志" test ! -e "$WORK/sd/logs/server-upgrade.log"
mkdir -p "$WORK/proxy/logs" "$WORK/proxy/conf"
printf 'proxy log\n' > "$WORK/proxy/logs/access.log"
curl -s -X PUT "$BASE/api/nodes/$N2/nginx" -d "{\"bin\":\"$WORK/proxy/missing-nginx\",\"prefix\":\"$WORK/proxy\",\"conf_dir\":\"$WORK/proxy/conf\"}" > /dev/null
expect_contains "清空反代日志" '"result":"ok"' curl -s -X POST "$BASE/api/nodes/$N2/nginx/logs/clear" -d '{"file":"access.log"}'
check "反代日志文件保留且已截断" test -f "$WORK/proxy/logs/access.log"
check "反代日志内容为空" test ! -s "$WORK/proxy/logs/access.log"
expect_contains "清空操作审计" '"result":"ok"' curl -s -X POST "$BASE/api/audit/clear" -d '{}'
expect_contains "保留本次清空审计记录" '"path":"/api/audit/clear"' curl -s "$BASE/api/audit?n=5"

# 停止
expect_contains "停止服务" '"result":"ok"' curl -s -X POST "$B1/stop"

# A third Agent exposes only path-based WebSocket control; test direct and
# jump-host dialing over the same HTTP-style path without a raw TCP listener.
mkdir -p "$WORK/a3"
printf 'listen_addr: 127.0.0.1:17719\ncontrol_ws_listen: 127.0.0.1:17721\ncontrol_ws_path: /jarpilot\ntoken: e2etok\nnode_name: e2e-ws\n' > "$WORK/a3/agent.yaml"
if [ "${E2E_TLS:-0}" = "1" ]; then
  printf 'control_tls_cert_file: %s/tls.crt\ncontrol_tls_key_file: %s/tls.key\n' "$WORK" "$WORK" >> "$WORK/a3/agent.yaml"
fi
"$WORK/agent" run --data-dir "$WORK/a3" > "$WORK/a3.log" 2>&1 &
expect_contains "正向路径 WebSocket 拨号已保存" '"result":"ok"' curl -s -X POST "$BASE/api/dial" -d '{"endpoint":"127.0.0.1:17721/jarpilot"}'
N3=""
for i in $(seq 1 30); do
  N3=$(curl -s "$BASE/api/nodes" | python3 -c 'import json,sys; print(next((n["id"] for n in json.load(sys.stdin) if n["name"]=="e2e-ws" and n["online"]), ""))' 2>/dev/null)
  [ -n "$N3" ] && break
  sleep 1
done
check "正向路径 WebSocket 节点上线" test -n "$N3"
curl -s -X POST "$BASE/api/dial/remove" -d '{"endpoint":"127.0.0.1:17721/jarpilot"}' > /dev/null
for i in $(seq 1 10); do
  online=$(curl -s "$BASE/api/nodes" | python3 -c 'import json,sys; print(any(n["name"]=="e2e-ws" and n["online"] for n in json.load(sys.stdin)))' 2>/dev/null)
  [ "$online" = "False" ] && break
  sleep 1
done
expect_contains "跳板路径拨号已保存" '"result":"ok"' curl -s -X POST "$BASE/api/dial" -d "{\"endpoint\":\"via://$N2/127.0.0.1:17721/jarpilot\"}"
online="False"
for i in $(seq 1 30); do
  online=$(curl -s "$BASE/api/nodes" | python3 -c 'import json,sys; print(any(n["name"]=="e2e-ws" and n["online"] for n in json.load(sys.stdin)))' 2>/dev/null)
  [ "$online" = "True" ] && break
  sleep 1
done
check "跳板 via://IP:端口/路径 WebSocket 节点上线" test "$online" = "True"

say ""
say "== 结果: PASS=$PASS FAIL=$FAIL =="
[ "$FAIL" = "0" ]
