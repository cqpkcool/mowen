#!/usr/bin/env bash
# P1-3 评审可取消 + 评审级独立超时 e2e 一键运行器：
#   1) 启动假模型端点（worker-model=正常回复；ev-reviewer 走默认剧本 FP；
#      REVIEW_ROUND_DELAY_MS 拉长评审员每轮调用，制造可点「停止」的「评审进行中」窗口）
#   2) 启动 mowen-go 服务实例
#   3) 运行 verify_review_cancel_live.js：评审进行中点停止 → 断言 run=cancelled / decision=cancel /
#      modelConfigJSON.timeoutMs=120000 / 无 console 错误
#   4) 回收两个进程

set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

FAKE_PORT="${FAKE_PORT:-18998}"
PORT="${PORT:-18179}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/review_cancel_live_$(date +%y%m%d_%H%M%S)_$$}"
mkdir -p "$ROOTDIR/ws"

# 评审员每轮延时（拉长「评审进行中」窗口至 ~15s，足够在窗口内点停止）：固定 15s。
REVIEW_ROUND_DELAY_MS="${REVIEW_ROUND_DELAY_MS:-15000}"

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

echo "▶ 启动假模型端点 (ev-reviewer 默认 FP；REVIEW_ROUND_DELAY_MS=${REVIEW_ROUND_DELAY_MS}) on :$FAKE_PORT"
env PORT="$FAKE_PORT" \
  "REVIEW_ROUND_DELAY_MS=$REVIEW_ROUND_DELAY_MS" \
  "$NODE_BIN" e2e/fake_llm_server.js >/tmp/review_cancel_fake.log 2>&1 &
FAKE_PID=$!

echo "▶ 启动服务实例 on :$PORT（rootDir=$ROOTDIR）"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$PORT" >/tmp/review_cancel_srv.log 2>&1 &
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
  echo "--- server log ---"; tail -20 /tmp/review_cancel_srv.log
  echo "--- fake log ---"; tail -20 /tmp/review_cancel_fake.log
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

echo "▶ 运行 e2e：verify_review_cancel_live.js"
PORT="$PORT" FAKE="http://127.0.0.1:${FAKE_PORT}" "$NODE_BIN" e2e/verify_review_cancel_live.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "REVIEW_CANCEL_OK"; else echo "REVIEW_CANCEL_FAIL rc=$rc"; fi
exit $rc
