#!/usr/bin/env bash
# 验证「内联审批记录只显示当前最新 task 关联跑次 + 全屏时间线展示全部历史」。
#
#   1) 启动假模型端点（REVIEW_SCRIPT_cur-reviewer=F1P：第 1 次 FAIL → 修订 → 第 2 次 PASS）
#   2) 启动 mowen-go 服务实例（含最新 build）
#   3) 运行 verify_review_cur_task.js 校验 C1–C7
#   4) 回收两个进程
#
# 注意：假模型按 **model 分别** 计数与取剧本（model 名含 "reviewer" 才走评审剧本），
#   变量名带连字符不是合法 shell 标识符，必须用 env 'K=V' 形式。

set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

FAKE_PORT="${FAKE_PORT:-18997}"
PORT="${PORT:-18177}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-bin/server_real.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/review_curtask_$(date +%y%m%d_%H%M%S)_$$}"
# 【坑】不要用「固定目录 + rm -rf」清库：safe-delete 会拦截批量删除（>50 文件需按 turn 确认，
# 且 genie-trash 在密集连跑套件时会 "Some operations were aborted" 直接 FAIL_CLOSED）。
# 改为每次运行用唯一目录（时间戳 + PID），从根本上不依赖删除。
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

echo "▶ 启动假模型端点 (REVIEW_SCRIPT_cur-reviewer=F1P) on :$FAKE_PORT"
env PORT="$FAKE_PORT" \
  'REVIEW_SCRIPT_cur-reviewer=F1P' \
  "$NODE_BIN" e2e/fake_llm_server.js >/tmp/review_curtask_fake.log 2>&1 &
FAKE_PID=$!

echo "▶ 启动服务实例 on :$PORT（rootDir=$ROOTDIR）"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$PORT" >/tmp/review_curtask_srv.log 2>&1 &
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
  echo "--- server log ---"; tail -20 /tmp/review_curtask_srv.log
  echo "--- fake log ---"; tail -20 /tmp/review_curtask_fake.log
  exit 1
fi
echo "✓ 前置就绪 (server=$code fake=$fcode)"

norm_path() { printf '%s' "$1" | tr -d '\\/' | tr 'A-Z' 'a-z'; }
health_root=$(curl -s -m 4 --noproxy '*' "http://127.0.0.1:${PORT}/api/health" \
  | grep -o '"rootDir":"[^"]*"' | head -1 | cut -d'"' -f4)
if [ -n "$health_root" ] && [ "$(norm_path "$health_root")" != "$(norm_path "$ROOTDIR")" ]; then
  echo "x 端口 ${PORT} 上的服务不是本次启动的实例（rootDir=${health_root}，期望 ${ROOTDIR}）"
  echo "  多半是上一轮孤儿进程未清干净：新服务 bind 失败，探测却打到了旧实例上。"
  exit 1
fi
echo "√ 服务身份校验通过（rootDir 与本次一致）"

echo "▶ 运行 e2e：verify_review_cur_task.js"
BASE="http://127.0.0.1:${PORT}" FAKE="http://127.0.0.1:${FAKE_PORT}" \
  DB="${ROOTDIR}/worker.db" WDIR="${ROOTDIR}/wd" \
  "$NODE_BIN" e2e/verify_review_cur_task.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "REVIEW_CUR_TASK_OK"; else echo "REVIEW_CUR_TASK_FAIL rc=$rc"; fi
exit $rc
