#!/usr/bin/env bash
# 评审跑次明细弹窗「▶ 测试本次请求」e2e 一键运行器：
#   1) 启动假模型端点（甲 F1P，乙 P；已放行 CORS，供浏览器直连重提交）
#   2) 启动 mowen-go 服务实例
#   3) 运行 verify_test_run_modal.js，断言：
#        - URL 行内有测试按钮 → 点击弹出窗体
#        - 提交数据以 pretty JSON 预填（含重建出的 model/messages）
#        - 改参数 → 重新提交 → 响应以折叠 JSON 呈现且反映改动
#        - 恢复原始 / Esc 不穿透
#   4) 回收两个进程
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

FAKE_PORT="${FAKE_PORT:-18998}"
MERGE_PORT="${MERGE_PORT:-18163}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/tr_test_$(date +%y%m%d_%H%M%S)_$$}"
mkdir -p "$ROOTDIR" "D:/tmp/tr_test"

free_port() {
  local pids
  pids=$(netstat -ano | awk -v p=":$1" '$4=="LISTENING" && $2 ~ (p "$") {print $5}' | sort -u)
  [ -z "$pids" ] && return 0
  for pid in $pids; do MSYS_NO_PATHCONV=1 taskkill /PID "$pid" /F /T >/dev/null 2>&1; done
  sleep 1
}
free_port "$MERGE_PORT"
free_port "$FAKE_PORT"

cleanup() {
  [ -n "${FAKE_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$FAKE_PID" /F /T >/dev/null 2>&1
  [ -n "${SRV_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$SRV_PID" /F /T >/dev/null 2>&1
}
trap cleanup EXIT

echo "▶ 启动假模型端点 on :$FAKE_PORT"
env PORT="$FAKE_PORT" \
  'REVIEW_SCRIPT_reviewer-A=F1P' \
  'REVIEW_SCRIPT_reviewer-B=P' \
  "$NODE_BIN" e2e/fake_llm_server.js >/tmp/tr_test_fake.log 2>&1 &
FAKE_PID=$!

echo "▶ 启动服务实例 on :$MERGE_PORT"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$MERGE_PORT" >/tmp/tr_test_srv.log 2>&1 &
SRV_PID=$!

probe() { curl -s -m 4 --noproxy '*' -o /dev/null -w '%{http_code}' "$1" 2>/dev/null; }
echo "▶ 等待服务就绪…"
code=000; fcode=000
for i in $(seq 1 40); do
  code=$(probe "http://127.0.0.1:${MERGE_PORT}/api/health")
  fcode=$(probe "http://127.0.0.1:${FAKE_PORT}/v1/models")
  if [ "$code" = "200" ] && [ "$fcode" = "200" ]; then break; fi
  sleep 1
done
if [ "$code" != "200" ] || [ "$fcode" != "200" ]; then
  echo "✗ 前置进程未就绪：server=$code fake=$fcode"
  exit 1
fi
echo "✓ 前置就绪 (server=$code fake=$fcode)"
norm_path() { printf '%s' "$1" | tr -d '\\/' | tr 'A-Z' 'a-z'; }
health_root=$(curl -s -m 4 --noproxy '*' "http://127.0.0.1:${MERGE_PORT}/api/health" \
  | grep -o '"rootDir":"[^"]*"' | head -1 | cut -d'"' -f4)
if [ -n "$health_root" ] && [ "$(norm_path "$health_root")" != "$(norm_path "$ROOTDIR")" ]; then
  echo "x 端口 ${MERGE_PORT} 上的服务不是本次启动（rootDir=${health_root}）"
  exit 1
fi
echo "√ 服务身份校验通过"

echo "▶ 运行 e2e：verify_test_run_modal.js"
PORT="$MERGE_PORT" FAKE="http://127.0.0.1:${FAKE_PORT}" "$NODE_BIN" e2e/verify_test_run_modal.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "TR_MODAL_OK"; else echo "TR_MODAL_FAIL rc=$rc"; fi
exit $rc
