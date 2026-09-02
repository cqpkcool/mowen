#!/usr/bin/env bash
# 评审「达上限彻底停发终审通知」e2e 一键运行器：
#   1) 启动假模型端点（ev-reviewer=FF 恒 FAIL）
#   2) 启动 mowen-go 服务实例
#   3) 运行 verify_review_no_cap_notify.js 校验「已改到第 N 轮仍未通过」包裹消息不会再下发到 worker
#   4) 回收两个进程
#
# 用法：bash e2e/run_review_no_cap_notify.sh
# 覆盖端口/假端口：FAKE_PORT=18998 PORT=18179 MAX_REVS=2 bash e2e/run_review_no_cap_notify.sh

set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

FAKE_PORT="${FAKE_PORT:-18998}"
PORT="${PORT:-18179}"
MAX_REVS="${MAX_REVS:-2}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/review_no_cap_$(date +%y%m%d_%H%M%S)_$$}"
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

echo "▶ 启动假模型端点 (ev-reviewer=FF 恒FAIL) on :$FAKE_PORT"
env PORT="$FAKE_PORT" \
  'REVIEW_SCRIPT_ev-reviewer=FF' \
  "$NODE_BIN" e2e/fake_llm_server.js >/tmp/review_no_cap_fake.log 2>&1 &
FAKE_PID=$!

echo "▶ 启动服务实例 on :$PORT（rootDir=$ROOTDIR, maxRevisions=$MAX_REVS）"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$PORT" >/tmp/review_no_cap_srv.log 2>&1 &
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
  echo "--- server log ---"; tail -20 /tmp/review_no_cap_srv.log
  echo "--- fake log ---"; tail -20 /tmp/review_no_cap_fake.log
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

echo "▶ 运行 e2e：verify_review_no_cap_notify.js"
PORT="$PORT" FAKE="http://127.0.0.1:${FAKE_PORT}" MAX_REVS="$MAX_REVS" \
  "$NODE_BIN" e2e/verify_review_no_cap_notify.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "REVIEW_NO_CAP_OK"; else echo "REVIEW_NO_CAP_FAIL rc=$rc"; fi
exit $rc