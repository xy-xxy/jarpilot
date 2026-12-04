#!/usr/bin/env bash
# 控制端 certs 文件夹启用 HTTPS 的实机检查（macOS/Linux，需要 openssl、curl、python3）：
# 同一端口的 HTTPS 和 HTTP、ws:// 与 wss:// 的 Agent、经 HTTPS 部署 JAR、
# 证书有问题时不启动、取走证书后回到 HTTP。
# HTTPS_SERVER_BIN / HTTPS_AGENT_BIN 用现成的程序；HTTPS_OLD_AGENT_BIN 再接一台旧版 Agent（ws://）。
set -u
cd "$(dirname "$0")/.."

GO=${GO:-go1.20.14}
command -v "$GO" >/dev/null 2>&1 || GO="$HOME/go/bin/go1.20.14"
WORK=$(mktemp -d /tmp/jarpilot-https.XXXXXX)
PORT=17796
HOST="127.0.0.1:$PORT"
AUTH="admin:https-admin-password-123"
PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ✓ %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  ✗ %s\n' "$1"; }
expect() { # expect <desc> <needle> <cmd...>
  local desc=$1 needle=$2 out; shift 2
  out=$("$@" 2>&1)
  if printf '%s' "$out" | grep -q -- "$needle"; then ok "$desc"; else bad "$desc（实际：${out:0:200}）"; fi
}
cleanup() { pkill -TERM -f "$WORK" 2>/dev/null; sleep 1; rm -rf "$WORK"; }
trap cleanup EXIT

if [ -n "${HTTPS_SERVER_BIN:-}" ]; then cp "$HTTPS_SERVER_BIN" "$WORK/server"; else "$GO" build -o "$WORK/server" ./cmd/jarpilot-server || exit 1; fi
if [ -n "${HTTPS_AGENT_BIN:-}" ]; then cp "$HTTPS_AGENT_BIN" "$WORK/agent"; else "$GO" build -o "$WORK/agent" ./cmd/jarpilot-agent || exit 1; fi
echo "server: $("$WORK/server" --version)  agent: $("$WORK/agent" --version)"

mkdir -p "$WORK/sd/certs"
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$WORK/sd/certs/jarpilot.key" -out "$WORK/sd/certs/jarpilot.crt" \
  -days 30 -subj '/CN=127.0.0.1' -addext 'subjectAltName=IP:127.0.0.1' >/dev/null 2>&1 || { echo "openssl 生成证书失败"; exit 1; }
cp "$WORK/sd/certs/jarpilot.crt" "$WORK/ca.crt"
printf 'listen_addr: %s\ntoken: httpstok\nui_password: https-admin-password-123\n' "$HOST" > "$WORK/sd/server.yaml"

agent_cfg() { # agent_cfg <dir> <api port> <name> <server_url> [extra]
  mkdir -p "$WORK/$1/services" "$WORK/apps-$1"
  printf 'listen_addr: 127.0.0.1:%s\nserver_url: %s\ntoken: httpstok\nnode_name: %s\n%s' "$2" "$4" "$3" "${5:-}" > "$WORK/$1/agent.yaml"
  echo "V1-$3" > "$WORK/apps-$1/app.jar"
  printf 'name: app\njar: %s\nexec: ["/bin/sh", "-c", "sleep 300"]\nauto_start: false\n' "$WORK/apps-$1/app.jar" > "$WORK/$1/services/app.yaml"
}
agent_cfg plain 17731 https-ws "ws://$HOST"
agent_cfg secure 17732 https-wss "wss://$HOST" "tls_ca_file: $WORK/ca.crt
"
AGENTS="plain secure"
if [ -n "${HTTPS_OLD_AGENT_BIN:-}" ]; then
  cp "$HTTPS_OLD_AGENT_BIN" "$WORK/old-agent"
  agent_cfg old 17733 https-old "ws://$HOST"
  AGENTS="$AGENTS old"
fi

start_server() { "$WORK/server" run --data-dir "$WORK/sd" >> "$WORK/server.out" 2>&1 & SERVER_PID=$!; }
stop_server() { kill "$SERVER_PID" 2>/dev/null; wait "$SERVER_PID" 2>/dev/null; }
S="curl -s --cacert $WORK/ca.crt -u $AUTH"   # HTTPS, certificate checked
P="curl -s -u $AUTH"                         # plain HTTP
online() { $1 "$2/api/nodes" | python3 -c 'import sys,json;print(" ".join(sorted(n["name"] for n in json.load(sys.stdin) if n.get("online"))))' 2>/dev/null; }
wait_online() { # wait_online <curl> <base> <names>
  for _ in $(seq 1 60); do [ "$(online "$1" "$2")" = "$3" ] && return 0; sleep 0.5; done; return 1
}

echo "== 放进 certs 文件夹后启动 =="
start_server
for dir in $AGENTS; do
  bin="$WORK/agent"; [ "$dir" = old ] && bin="$WORK/old-agent"
  "$bin" run --data-dir "$WORK/$dir" > "$WORK/$dir.out" 2>&1 &
done
want="https-ws https-wss"; [ -n "${HTTPS_OLD_AGENT_BIN:-}" ] && want="https-old https-ws https-wss"
want_plain=$(echo "$want" | sed 's/ https-wss//')
if wait_online "$S" "https://$HOST" "$want"; then ok "Agent 全部在线：$want"; else bad "Agent 在线：$(online "$S" "https://$HOST")"; fi
expect "日志写明已启用 HTTPS 和证书来源" "已启用 HTTPS，证书 $WORK/sd/certs/jarpilot.crt" cat "$WORK/sd/logs/server.log"
if grep -q tls_ "$WORK/sd/server.yaml"; then bad "server.yaml 被写入证书路径"; else ok "server.yaml 没写入证书路径"; fi
expect "HTTPS 校验证书通过、接口可用" '"tls_cert_file":"'"$WORK/sd/certs/jarpilot.crt"'"' $S "https://$HOST/api/server/info"
expect "控制端信息带证书到期时间" '"tls_expires_at"' $S "https://$HOST/api/server/info"
expect "HTTPS 打开登录页" '200' curl -s -o /dev/null -w '%{http_code}' --cacert "$WORK/ca.crt" "https://$HOST/login"
expect "HTTP 打开控制台转到 HTTPS" "302 https://$HOST/" curl -s -o /dev/null -w '%{http_code} %{redirect_url}' -H 'Accept: text/html' "http://$HOST/"
expect "HTTP 打开登录页转到 HTTPS" "302 https://$HOST/login?from=x" curl -s -o /dev/null -w '%{http_code} %{redirect_url}' "http://$HOST/login?from=x"
expect "HTTP 接口照常可用（旧脚本、下级）" "https-ws" $P "http://$HOST/api/nodes"

echo "== 经 HTTPS 部署 JAR =="
for pair in "plain:https-ws" "secure:https-wss"; do
  dir=${pair%%:*}; name=${pair#*:}
  id=$($S "https://$HOST/api/nodes" | python3 -c "import json,sys;print([n['id'] for n in json.load(sys.stdin) if n['name']=='$name'][0])")
  echo "V2-$name" > "$WORK/new-$dir.jar"
  $S -F "file=@$WORK/new-$dir.jar" "https://$HOST/api/nodes/$id/services/app/jar" > "$WORK/deploy-$dir.out"
  expect "经 HTTPS 部署到 $name" "V2-$name" cat "$WORK/apps-$dir/app.jar"
done

echo "== 证书有问题时按 HTTP 运行并说明原因 =="
stop_server
mv "$WORK/sd/certs/jarpilot.key" "$WORK/jarpilot.key"
start_server
if wait_online "$P" "http://$HOST" "$want_plain"; then ok "缺私钥时控制端按 HTTP 运行，ws:// 的 Agent 在线"; else bad "缺私钥时：$(online "$P" "http://$HOST")"; fi
expect "控制端信息写明 HTTPS 未启用的原因" '"tls_error":"证书文件夹.*没有私钥' $P "http://$HOST/api/server/info"
expect "server.log 写明按 HTTP 运行和原因" "证书文件夹里的证书没有启用，控制端按 HTTP 运行：.*没有私钥" cat "$WORK/sd/logs/server.log"
expect "缺私钥时 HTTP 登录页不跳转" '200' curl -s -o /dev/null -w '%{http_code}' "http://$HOST/login"

echo "== 自建 CA 和本机证书放在一起 =="
stop_server
rm -f "$WORK/sd/certs/"*
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$WORK/sd/certs/ca.key" -out "$WORK/sd/certs/ca.crt" -days 30 -subj '/CN=https-test-ca' >/dev/null 2>&1
openssl req -newkey rsa:2048 -nodes -keyout "$WORK/sd/certs/203.0.113.7.key" -out "$WORK/sd/certs/203.0.113.7.csr" -subj '/CN=127.0.0.1' >/dev/null 2>&1
printf 'subjectAltName=IP:127.0.0.1\n' > "$WORK/ext.cnf"
openssl x509 -req -in "$WORK/sd/certs/203.0.113.7.csr" -CA "$WORK/sd/certs/ca.crt" -CAkey "$WORK/sd/certs/ca.key" -CAcreateserial \
  -out "$WORK/sd/certs/203.0.113.7.crt" -days 30 -extfile "$WORK/ext.cnf" >/dev/null 2>&1
cp "$WORK/sd/certs/ca.crt" "$WORK/ca.crt"   # the wss:// Agent now trusts the CA
start_server
if wait_online "$S" "https://$HOST" "$want"; then ok "用 CA 签发的本机证书启用 HTTPS，Agent 全部在线"; else bad "Agent 在线：$(online "$S" "https://$HOST")"; fi
expect "自动选中本机证书" "\"tls_cert_file\":\"$WORK/sd/certs/203.0.113.7.crt\"" $S "https://$HOST/api/server/info"
expect "日志写明没用上的 CA 文件" "ca.crt、ca.key 没有使用" cat "$WORK/sd/logs/server.log"

echo "== 取走证书后回到 HTTP =="
stop_server
rm -f "$WORK/sd/certs/"*
start_server
if wait_online "$P" "http://$HOST" "$want_plain"; then ok "HTTP 下 ws:// 的 Agent 在线：$want_plain"; else bad "HTTP 下 Agent 在线：$(online "$P" "http://$HOST")"; fi
expect "HTTP 打开登录页不再跳转" '200' curl -s -o /dev/null -w '%{http_code}' "http://$HOST/login"
if curl -s -o /dev/null --max-time 3 --cacert "$WORK/ca.crt" "https://$HOST/login"; then bad "取走证书后 HTTPS 仍可用"; else ok "取走证书后不再提供 HTTPS"; fi
stop_server

echo "== 结果: PASS=$PASS FAIL=$FAIL =="
[ "$FAIL" -eq 0 ]
