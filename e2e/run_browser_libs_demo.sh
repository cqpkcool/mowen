#!/usr/bin/env bash
# 浏览器自动化三库【真实业务接入】演示的一键运行器：
#   起 fake_llm_server（CASSETTE_NAME=browser_libs_demo，稳定磁带名）+ mowen-go 服务实例，
#   跑 verify_browser_libs_demo.js，验证 visual/dom-mock/sentinel 在真实前端场景下端到端闭环。
#
# 用法：
#   首次建视觉基线： UPDATE_VISUAL=1 bash e2e/run_browser_libs_demo.sh
#   常规运行：       bash e2e/run_browser_libs_demo.sh

set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

FAKE_PORT="${FAKE_PORT:-18994}"
PORT="${PORT:-18174}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/browser_libs_demo_$(date +%y%m%d_%H%M%S)_$$}"
mkdir -p "$ROOTDIR/ws"

free_port() {
  local pids
  pids=$(netstat -ano | awk -v p=":$1" '$4=="LISTENING" && $2 ~ (p "$") {print $5}' | sort -u)
  [ -z "$pids" ] && return 0
  echo "  ! 端口 $1 上有残留监听，清理: $(echo $pids | tr '\n' ' ')"
  for pid in $pids; do MSYS_NO_PATHCONV=1 taskkill /PID "$pid" /F /T >/dev/null 2>&1; done
  sleep 1
}
free_port "$PORT"
free_port "$FAKE_PORT"

cleanup() {
  [ -n "${FAKE_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$FAKE_PID" /F /T >/dev/null 2>&1
  [ -n "${SRV_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$SRV_PID" /F /T >/dev/null 2>&1
}
trap cleanup EXIT

echo "▶ 启动假模型端点 on :$FAKE_PORT (CASSETTE_NAME=browser_libs_demo)"
env PORT="$FAKE_PORT" \
  CASSETTE_NAME=browser_libs_demo \
  "$NODE_BIN" e2e/fake_llm_server.js >/tmp/browser_libs_demo_fake.log 2>&1 &
FAKE_PID=$!

echo "▶ 启动服务实例 on :$PORT（rootDir=$ROOTDIR）"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$PORT" >/tmp/browser_libs_demo_srv.log 2>&1 &
SRV_PID=$!

probe() { curl -s -m 4 --noproxy '*' -o /dev/null -w '%{http_code}' "$1" 2>/dev/null; }
echo "▶ 等待服务就绪…"
code=000; fcode=000
for i in $(seq 1 40); do
  code=$(probe "http://127.0.0.1:${PORT}/api/health")
  fcode=$(probe "http://127.0.0.1:${FAKE_PORT}/v1/models")
  if [ "$code" = "200" ] && [ "$fcode" = "200" ]; then break; fi
  sleep 1
done
if [ "$code" != "200" ] || [ "$fcode" != "200" ]; then
  echo "✗ 前置进程未就绪：server=$code fake=$fcode"
  echo "--- server log ---"; tail -20 /tmp/browser_libs_demo_srv.log
  echo "--- fake log ---"; tail -20 /tmp/browser_libs_demo_fake.log
  exit 1
fi
echo "✓ 前置就绪 (server=$code fake=$fcode)"

norm_path() { printf '%s' "$1" | tr -d '\\/' | tr 'A-Z' 'a-z'; }
health_root=$(curl -s -m 4 --noproxy '*' "http://127.0.0.1:${PORT}/api/health" \
  | grep -o '"rootDir":"[^"]*"' | head -1 | cut -d'"' -f4)
if [ -n "$health_root" ] && [ "$(norm_path "$health_root")" != "$(norm_path "$ROOTDIR")" ]; then
  echo "x 端口 ${PORT} 上的服务不是本次启动的实例（rootDir=${health_root}，期望 ${ROOTDIR}）"
  exit 1
fi
echo "√ 服务身份校验通过（rootDir 与本次一致）"

echo "▶ 运行 e2e：verify_browser_libs_demo.js"
BASE="http://127.0.0.1:${PORT}" PORT="${PORT}" FAKE="http://127.0.0.1:${FAKE_PORT}" ROOTDIR="$ROOTDIR" \
  UPDATE_VISUAL="${UPDATE_VISUAL:-0}" \
  "$NODE_BIN" e2e/verify_browser_libs_demo.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "BROWSER_LIBS_DEMO_OK"; else echo "BROWSER_LIBS_DEMO_FAIL rc=$rc"; fi
exit $rc
