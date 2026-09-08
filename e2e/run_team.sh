#!/usr/bin/env bash
# team 模块端到端回归：独立启动服务实例，用 Playwright 覆盖团队 CRUD / 成员管理 / manager 设置。

set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

SRV_PORT="${SRV_PORT:-18130}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/team_e2e_$(date +%y%m%d_%H%M%S)_$$}"
mkdir -p "$ROOTDIR"

free_port() {
  local pids
  pids=$(netstat -ano | awk -v p=":$1" '$4=="LISTENING" && $2 ~ (p "$") {print $5}' | sort -u)
  [ -z "$pids" ] && return 0
  echo "  ! 端口 $1 上有残留监听，清理: $(echo $pids | tr '\n' ' ')"
  for pid in $pids; do MSYS_NO_PATHCONV=1 taskkill /PID "$pid" /F /T >/dev/null 2>&1; done
  sleep 1
}

cleanup() {
  [ -n "${SRV_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$SRV_PID" /F /T >/dev/null 2>&1
}
trap cleanup EXIT

free_port "$SRV_PORT"

echo "▶ 启动服务实例 on :$SRV_PORT (rootDir=$ROOTDIR)"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$SRV_PORT" >/tmp/team_e2e_srv.log 2>&1 &
SRV_PID=$!

probe() { curl -s -m 4 --noproxy '*' -o /dev/null -w '%{http_code}' "$1" 2>/dev/null; }
echo "▶ 等待服务就绪…"
code=000
for i in $(seq 1 40); do
  code=$(probe "http://127.0.0.1:${SRV_PORT}/api/health")
  if [ "$code" = "200" ]; then break; fi
  sleep 1
done
if [ "$code" != "200" ]; then
  echo "✗ 服务未就绪：code=$code"; echo "--- server log ---"; tail -20 /tmp/team_e2e_srv.log; exit 1
fi
echo "✓ 服务就绪 (code=$code)"

norm_path() { printf '%s' "$1" | tr -d '\\/' | tr 'A-Z' 'a-z'; }
health_root=$(curl -s -m 4 --noproxy '*' "http://127.0.0.1:${SRV_PORT}/api/health" \
  | grep -o '"rootDir":"[^"]*"' | head -1 | cut -d'"' -f4)
if [ -n "$health_root" ] && [ "$(norm_path "$health_root")" != "$(norm_path "$ROOTDIR")" ]; then
  echo "✗ 端口 ${SRV_PORT} 上的服务不是本次启动的实例"
  exit 1
fi
echo "√ 服务身份校验通过"

echo "▶ 运行 e2e：verify_team.js"
BASE="http://127.0.0.1:${SRV_PORT}" CHROME_PATH="C:/Program Files/Google/Chrome/Application/chrome.exe" "$NODE_BIN" e2e/verify_team.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "TEAM_E2E_OK"; else echo "TEAM_E2E_FAIL rc=$rc"; fi
exit $rc
