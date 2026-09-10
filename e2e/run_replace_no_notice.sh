#!/usr/bin/env bash
# Replace 路径不发 busy notice 的回归：同 (worker,session) 重发应不渲染
# 「已收到你的信息，当前有任务正在执行…」气泡。
#
# 复现条件：第一次提交后任务仍 in-flight（假模型 DELAY_MS 让响应延迟），
# 立即第二次提交同文本 → 触发 replace。修复前会 publish 一条 NOTICE，
# SubscribeAndReplayFrom 会把它重放给后续订阅者 → 渲染一个 notice 气泡。
# 修复后 produceStream 检测到 SubmitReplaced 码，跳过 notice publish →
# 订阅者收不到 → 0 notice 气泡。
#
# 验证方式：纯 HTTP。提交两次后开消费流，扫描一段时间内的事件，断言 0 条
# busy 文案的 notice。
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

FAKE_PORT="${FAKE_PORT:-18998}"
PORT="${PORT:-18142}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/replace_no_notice_$(date +%y%m%d_%H%M%S)_$$}"
mkdir -p "$ROOTDIR/ws"

# 假模型响应延迟 = 10s，确保第一次提交后任务仍 in-flight
DELAY_MS=10000
export DELAY_MS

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

echo "▶ 启动假模型端点 on :$FAKE_PORT (DELAY_MS=$DELAY_MS)"
env PORT="$FAKE_PORT" "$NODE_BIN" e2e/fake_llm_server.js >/tmp/replace_notice_fake.log 2>&1 &
FAKE_PID=$!

echo "▶ 启动服务实例 on :$PORT (rootDir=$ROOTDIR)"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$PORT" >/tmp/replace_notice_srv.log 2>&1 &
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
  echo "--- server log ---"; tail -20 /tmp/replace_notice_srv.log
  echo "--- fake log ---"; tail -20 /tmp/replace_notice_fake.log
  exit 1
fi
echo "✓ 前置就绪 (server=$code fake=$fcode)"

echo "▶ 运行 e2e：verify_replace_no_notice.js"
PORT="$PORT" FAKE="http://127.0.0.1:${FAKE_PORT}" "$NODE_BIN" e2e/verify_replace_no_notice.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "REPLACE_NO_NOTICE_OK"; else echo "REPLACE_NO_NOTICE_FAIL rc=$rc"; fi
exit $rc