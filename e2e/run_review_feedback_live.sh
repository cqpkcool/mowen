#!/usr/bin/env bash
# 验证「评审员精简版反馈在不刷新页面时即时出现（连接假死看门狗恢复）」的 e2e 一键运行器：
#   1) 启动假模型端点（REVIEW_SCRIPT_fb-reviewer=F1P，首轮评审员调用延时 30s 制造静默窗口）
#   2) 启动 mowen-go 服务实例
#   3) 运行 verify_review_feedback_live.js：用假死代理逼看门狗重连，断言评审气泡不刷新即出现且仅一次
#   4) 回收进程

set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

FAKE_PORT="${FAKE_PORT:-18998}"
PORT="${PORT:-18175}"
PROXY_PORT="${PROXY_PORT:-18996}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/feedback_live_$(date +%y%m%d_%H%M%S)_$$}"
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
free_port "$PROXY_PORT"

cleanup() {
  [ -n "${FAKE_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$FAKE_PID" /F /T >/dev/null 2>&1
  [ -n "${SRV_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$SRV_PID" /F /T >/dev/null 2>&1
}
trap cleanup EXIT

echo "▶ 启动假模型端点 (REVIEW_SCRIPT_fb-reviewer=F1P, REVIEWER_DELAY_MS=30000) on :$FAKE_PORT"
env PORT="$FAKE_PORT" \
  'REVIEW_SCRIPT_fb-reviewer=F1P' \
  REVIEWER_DELAY_MS=30000 \
  "$NODE_BIN" e2e/fake_llm_server.js >/tmp/feedback_live_fake.log 2>&1 &
FAKE_PID=$!

echo "▶ 启动服务实例 on :$PORT（rootDir=$ROOTDIR）"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$PORT" >/tmp/feedback_live_srv.log 2>&1 &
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
  echo "--- server log ---"; tail -20 /tmp/feedback_live_srv.log
  echo "--- fake log ---"; tail -20 /tmp/feedback_live_fake.log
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

echo "▶ 运行 e2e：verify_review_feedback_live.js"
PORT="$PORT" FAKE="http://127.0.0.1:${FAKE_PORT}" PROXY_PORT="$PROXY_PORT" \
  "$NODE_BIN" e2e/verify_review_feedback_live.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "REVIEW_FEEDBACK_LIVE_OK"; else echo "REVIEW_FEEDBACK_LIVE_FAIL rc=$rc"; fi
exit $rc
