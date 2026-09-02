#!/usr/bin/env bash
# P1-4 评审调度异步剥离 drain（review.async=true）e2e 验证：
#   复用 verify_review_process_live.js 的同一套断言，但在 rootDir 预置 config.properties 打开 review.async，
#   校验「评审链交给独立评审池、drain 立即释放 worker 调度槽」后，评审闭环（实时可见 + 逐轮落库 + 终态 approved）
#   与同步路径完全等价（producing 窗口由评审池持有，渲染不破）。
#
# 用法：bash e2e/run_review_process_async.sh

set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

FAKE_PORT="${FAKE_PORT:-18996}"
PORT="${PORT:-18178}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/review_process_async_$(date +%y%m%d_%H%M%S)_$$}"
mkdir -p "$ROOTDIR/ws"

# P1-4 开关：打开评审异步剥离 drain（覆盖嵌入默认 review.async=false）。
# seedUserFileIfAbsent 见到已存在则跳过，loadUserFile 会把 review.async=true 并入覆盖默认，其余键回落嵌入默认。
printf 'review.async=true\n' > "$ROOTDIR/config.properties"
echo "▶ review.async=true 已写入 $ROOTDIR/config.properties"

# 评审员每轮延时（拉长直播窗口）：4s × 2 轮 ≈ 8s 评审窗口，足够在窗口内断言实时气泡。
REVIEW_ROUND_DELAY_MS="${REVIEW_ROUND_DELAY_MS:-4000}"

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

echo "▶ 启动假模型端点 (ev-reviewer=F1P 首轮 FAIL；REVIEW_ROUND_DELAY_MS=${REVIEW_ROUND_DELAY_MS}) on :$FAKE_PORT"
env PORT="$FAKE_PORT" \
  'REVIEW_SCRIPT_ev-reviewer=F1P' \
  "REVIEW_ROUND_DELAY_MS=$REVIEW_ROUND_DELAY_MS" \
  "$NODE_BIN" e2e/fake_llm_server.js >/tmp/review_process_async_fake.log 2>&1 &
FAKE_PID=$!

echo "▶ 启动服务实例 on :$PORT（rootDir=$ROOTDIR，review.async=true）"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$PORT" >/tmp/review_process_async_srv.log 2>&1 &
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
  echo "--- server log ---"; tail -20 /tmp/review_process_async_srv.log
  echo "--- fake log ---"; tail -20 /tmp/review_process_async_fake.log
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

echo "▶ 运行 e2e：verify_review_process_live.js（review.async=true）"
PORT="$PORT" FAKE="http://127.0.0.1:${FAKE_PORT}" "$NODE_BIN" e2e/verify_review_process_live.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "REVIEW_PROCESS_ASYNC_OK"; else echo "REVIEW_PROCESS_ASYNC_FAIL rc=$rc"; fi
exit $rc
