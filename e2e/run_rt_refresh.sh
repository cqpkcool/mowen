#!/usr/bin/env bash
# 验证「scheduleRtRefresh is not defined」修复的一键运行器：
#   1) 启动 mowen-go 服务实例（须为重新 go build 后、含修复 app.js 的二进制）
#   2) 运行 verify_rt_refresh.js：Playwright 拦截 /chat/stream 注入合成 round 帧，
#      走前端真实 handleFrame -> roundSep -> scheduleRtRefresh 链路，断言无 ReferenceError
#   3) 回收进程
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

PORT="${PORT:-18175}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-server.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/rt_refresh_$(date +%y%m%d_%H%M%S)_$$}"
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

cleanup() {
  [ -n "${SRV_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$SRV_PID" /F /T >/dev/null 2>&1
}
trap cleanup EXIT

echo "▶ 启动服务实例 on :$PORT（rootDir=$ROOTDIR）"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$PORT" >/tmp/rt_refresh_srv.log 2>&1 &
SRV_PID=$!

probe() { curl -s -m 4 --noproxy '*' -o /dev/null -w '%{http_code}' "$1" 2>/dev/null; }
echo "▶ 等待服务就绪…"
code=000
for i in $(seq 1 40); do
  code=$(probe "http://127.0.0.1:${PORT}/api/health")
  if [ "$code" = "200" ]; then break; fi
  sleep 1
done
if [ "$code" != "200" ]; then
  echo "✗ 服务未就绪"; tail -20 /tmp/rt_refresh_srv.log; exit 1
fi
# 对暗号：确认端口上是本次启动的实例（防孤儿假绿）
health_root=$(curl -s -m 4 --noproxy '*' "http://127.0.0.1:${PORT}/api/health" \
  | grep -o '"rootDir":"[^"]*"' | head -1 | cut -d'"' -f4)
norm_path() { printf '%s' "$1" | tr -d '\\/' | tr 'A-Z' 'a-z'; }
if [ -n "$health_root" ] && [ "$(norm_path "$health_root")" != "$(norm_path "$ROOTDIR")" ]; then
  echo "x 端口 ${PORT} 不是本次实例（rootDir=${health_root}）"; exit 1
fi
echo "√ 服务就绪且身份校验通过"

env PORT="$PORT" WSDIR="$ROOTDIR/ws" "$NODE_BIN" e2e/verify_rt_refresh.js
RC=$?
echo "▶ verify 退出码: $RC"
exit $RC
