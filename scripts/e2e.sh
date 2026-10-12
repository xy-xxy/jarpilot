#!/usr/bin/env bash
# 一键端到端联调：本机起 server + 反向/正向各一个 agent（macOS/Linux）
# 用法: ./scripts/e2e.sh   （需已安装 go1.20.14，见 build.sh）
set -u
cd "$(dirname "$0")/.."

GO=${GO:-go1.20.14}
command -v "$GO" >/dev/null 2>&1 || GO="$HOME/go/bin/go1.20.14"

WORK=$(mktemp -d /tmp/jarpilot-e2e.XXXXXX)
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
  if printf '%s' "$out" | grep -q "$needle"; then ok "$desc"; else bad "$desc（got: ${out:0:120}）"; fi
}

cleanup() {
  pkill -TERM -f "$WORK" 2>/dev/null
  sleep 1
  rm -rf "$WORK"
}
trap cleanup EXIT

say "== 构建 =="
"$GO" build -o "$WORK/server" ./cmd/jarpilot-server || { say "构建失败"; exit 1; }
"$GO" build -o "$WORK/agent" ./cmd/jarpilot-agent || { say "构建失败"; exit 1; }

say "== 启动 server + 2 agents =="
mkdir -p "$WORK/sd" "$WORK/a1/services" "$WORK/a2/services" "$WORK/apps1" "$WORK/apps2"
printf 'listen_addr: 127.0.0.1:%s\ntoken: e2etok\ndial_agents: [127.0.0.1:17720]\n' "$PORT" > "$WORK/sd/server.yaml"
printf 'listen_addr: 127.0.0.1:17717\nserver_url: ws://127.0.0.1:%s\ntoken: e2etok\nnode_name: e2e-n1\n' "$PORT" > "$WORK/a1/agent.yaml"
printf 'listen_addr: 127.0.0.1:17718\ncontrol_listen: 127.0.0.1:17720\ncontrol_allow: [127.0.0.1]\ntoken: e2etok\nnode_name: e2e-n2\n' > "$WORK/a2/agent.yaml"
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
exec: ["/bin/sh", "-c", "cat $WORK/apps$i/app.jar; sleep 300"]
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

N1=$(curl -s "$BASE/api/nodes" | python3 -c "import json,sys;ns=json.load(sys.stdin);print([n['id'] for n in ns if n['name']=='e2e-n1'][0])")
N2=$(curl -s "$BASE/api/nodes" | python3 -c "import json,sys;ns=json.load(sys.stdin);print([n['id'] for n in ns if n['name']=='e2e-n2'][0])")
B1="$BASE/api/nodes/$N1/services/app"
B2="$BASE/api/nodes/$N2/services/app"

# 正向节点没有 server_url；文件大于两个分块，只能使用现有 TCP 连接完成。
python3 -c 'import sys; sys.stdout.buffer.write(bytes(range(256))*4096)' > "$WORK/large.bin"
expect_contains "正向 TCP 多块上传（无 server_url）" '"result":"ok"' curl -s -F "path=large.bin" -F "file=@$WORK/large.bin" "$B2/file"
check "正向上传字节完全一致" cmp "$WORK/large.bin" "$WORK/apps2/large.bin"

expect_contains "启动服务" '"result":"ok"' curl -s -X POST "$B1/start"
sleep 1
expect_contains "服务 running" '"state":"running"' curl -s "$BASE/api/nodes/$N1/services"
expect_contains "读取日志" 'V1-node1' curl -s "$B1/logs?lines=5"

# 崩溃拉起
PID=$(curl -s "$BASE/api/nodes/$N1/services" | python3 -c "import json,sys;print([s.get('pid',0) for s in json.load(sys.stdin) if s['name']=='app'][0])")
kill -9 "$PID" 2>/dev/null; sleep 3
expect_contains "崩溃自动拉起" '"restarts":1' curl -s "$BASE/api/nodes/$N1/services"

# 文件读写与安全
expect_contains "写配置文件" '"result":"ok"' curl -s -X POST "$B1/files/write" -d '{"path":"app.yml","content":"k: v"}'
expect_contains "读配置文件" 'k: v' curl -s -X POST "$B1/files/read" -d '{"path":"app.yml"}'
expect_contains "路径穿越被拒" '错误\|非法\|error' curl -s -X POST "$B1/files/read" -d '{"path":"../agent.yaml"}'

# 批量 jar 分发到两台
echo "V2-batch" > "$WORK/new.jar"
expect_contains "批量部署两台成功" '"ok":true.*"ok":true' sh -c "curl -s -F targets=$N2 -F file=@$WORK/new.jar '$B1/jar?restart=1' | tr -d '\n'"
sleep 1
expect_contains "节点1新版生效" 'V2-batch' cat "$WORK/apps1/app.jar"
expect_contains "节点2新版生效" 'V2-batch' cat "$WORK/apps2/app.jar"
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
  ok "前后端备份：双向连接、自动压缩、单条删除、凭据撤销、业务文件及PID保留"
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

# JDK 安装/删除
python3 - "$WORK" <<'EOF'
import sys,zipfile,os
w=sys.argv[1]
with zipfile.ZipFile(os.path.join(w,'jdk.zip'),'w') as f:
    f.writestr('jdk-x/bin/java','#!/bin/sh\necho j')
EOF
expect_contains "正向 TCP JDK 安装" '"has_java":true' curl -s -F "name=jdkE" -F "file=@$WORK/jdk.zip" "$BASE/api/nodes/$N2/jdks"
expect_contains "JDK 列表" '"jdkE"' curl -s "$BASE/api/nodes/$N2/jdks"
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

say ""
say "== 结果: PASS=$PASS FAIL=$FAIL =="
[ "$FAIL" = "0" ]
