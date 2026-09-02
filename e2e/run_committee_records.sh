#!/usr/bin/env bash
# 委员会面板结构 e2e 一键运行器（审批记录挂委员下 + 诊断记录/历史 tab 已移除）：
#   1) 启动服务实例（干净临时库）
#   2) 播种固定员工 / 工作室（seed_merge_workers.js）
#   3) 运行 verify_committee_records.js 断言 DOM 结构
#   4) 回收进程
#
# 用法：bash e2e/run_committee_records.sh

set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

PORT="${PORT:-18151}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/cm_records_$(date +%y%m%d_%H%M%S)_$$}"
# 【坑】不要用「固定目录 + rm -rf」清库：safe-delete 会拦截批量删除（>50 文件需按 turn 确认，
# 且 genie-trash 在密集连跑套件时会 "Some operations were aborted" 直接 FAIL_CLOSED），
# 一旦被拦库就没清干净 → 残留员工导致新建同名 409 → 报出一堆看似产品回归的假红。
# 改为每次运行用唯一目录（时间戳 + PID），从根本上不依赖删除。
mkdir -p "$ROOTDIR"
# ---------------------------------------------------------------------------
# 【坑·根因】Git Bash 下 `taskkill //PID X //F //T` 是**无效写法**，taskkill 会直接报
#   「错误: 无效参数/选项 - '//PID'」—— 也就是说 cleanup 从来没真正杀掉过子进程，
#   固定端口上会不断累积孤儿监听进程。新服务随后 bind 失败静默退出，但就绪探测 curl
#   仍能从孤儿拿到 200，于是测试跑在**上一轮的旧库**上，表现为员工重名 409、
#   评审从来不跑、反馈为空等一整片「假红」，极难定位。
# 唯一在本环境生效的写法是：MSYS_NO_PATHCONV=1 taskkill /PID <pid> /F /T
# ---------------------------------------------------------------------------
free_port() {
  local pids
  pids=$(netstat -ano | awk -v p=":$1" '$4=="LISTENING" && $2 ~ (p "$") {print $5}' | sort -u)
  [ -z "$pids" ] && return 0
  echo "  ! 端口 $1 上有残留监听，清理: $(echo $pids | tr '\n' ' ')"
  for pid in $pids; do MSYS_NO_PATHCONV=1 taskkill /PID "$pid" /F /T >/dev/null 2>&1; done
  sleep 1
}

free_port "$PORT"


cleanup() { [ -n "${SRV_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$SRV_PID" /F /T >/dev/null 2>&1; }
trap cleanup EXIT

echo "▶ 启动服务实例 on :$PORT（rootDir=$ROOTDIR）"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$PORT" >/tmp/cm_records_srv.log 2>&1 &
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
  echo "✗ 服务未就绪：$code"; tail -20 /tmp/cm_records_srv.log; exit 1
fi
echo "✓ 服务就绪"

echo "▶ 播种员工 / 工作室"
# SEED_REVIEWERS=1：本脚本断言的是「委员卡片下的审批记录区块」，需要工作室里真的有委员。
SEED_REVIEWERS=1 MERGE_PORT="$PORT" "$NODE_BIN" e2e/seed_merge_workers.js || { echo "✗ 播种失败"; exit 1; }

echo "▶ 运行 e2e：verify_committee_records.js"
BASE="http://127.0.0.1:${PORT}" "$NODE_BIN" e2e/verify_committee_records.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "COMMITTEE_RECORDS_OK"; else echo "COMMITTEE_RECORDS_FAIL rc=$rc"; fi
exit $rc
