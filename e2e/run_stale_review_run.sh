#!/usr/bin/env bash
# 评审跑次明细 404 处理回归测试（针对用户截图 bug）：
#   - 创建员工 + 评审员
#   - 在评审员卡片里人为注入一条 stale 的「审批记录」li（data-run=不存在的 rr-id）
#   - 点击该行 → 期望：弹窗显示「评审跑次不存在…已从列表移除」、
#     stale 行从 DOM 移除、出现 warn toast
#   - 干净退出

set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

PORT="${PORT:-18161}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-./bin/mowen-go.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/cm_stale_$(date +%y%m%d_%H%M%S)_$$}"
mkdir -p "$ROOTDIR"

free_port() {
  local pids
  pids=$(netstat -ano | awk -v p=":$1" '$4=="LISTENING" && $2 ~ (p "$") {print $5}' | sort -u)
  [ -z "$pids" ] && return 0
  for pid in $pids; do MSYS_NO_PATHCONV=1 taskkill /PID "$pid" /F /T >/dev/null 2>&1; done
  sleep 1
}
free_port "$PORT"
cleanup() { [ -n "${SRV_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$SRV_PID" /F /T >/dev/null 2>&1; }
trap cleanup EXIT

echo "▶ 启动服务 :$PORT rootDir=$ROOTDIR"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$PORT" >/tmp/cm_stale_srv.log 2>&1 &
SRV_PID=$!

probe() { curl -s -m 4 --noproxy '*' -o /dev/null -w '%{http_code}' "$1" 2>/dev/null; }
code=000
for i in $(seq 1 40); do
  code=$(probe "http://127.0.0.1:${PORT}/api/health")
  if [ "$code" = "200" ]; then break; fi
  sleep 1
done
if [ "$code" != "200" ]; then
  echo "✗ 服务未就绪：$code"; tail -20 /tmp/cm_stale_srv.log; exit 1
fi
echo "✓ 服务就绪"

echo "▶ 运行 e2e：verify_stale_review_run.js"
BASE="http://127.0.0.1:${PORT}" "$NODE_BIN" e2e/verify_stale_review_run.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "STALE_RUN_OK"; else echo "STALE_RUN_FAIL rc=$rc"; fi
exit $rc