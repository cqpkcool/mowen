#!/usr/bin/env bash
# 全量 e2e 基线回归总入口（area1–area8 共 137 项断言的分布）：
#   - 20 个 SELF-START 套件：各自启 fake+server、唯一 ROOTDIR、free_port 清端口，顺序跑。
#   - 1 个 run_merge_suite.sh 外部依赖型：本脚本先起 server(18120)+fake(18998)，跑完再回收。
# 单套失败不中断，全部跑完汇总 SUMMARY（PASS/FAIL 计数 + 失败清单），退出码 0/1。
# 用途：确认某次代码改动（如 chatStatus 三态）对全工程 e2e 基线零回退。

set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
export SERVER_BIN

# 所有 SELF-START 套件（不含外部依赖的 merge_suite）
SELF_SUITES=(
  run_serial_review.sh
  run_feedback_text.sh
  run_run_detail_task.sh
  run_review_scope.sh
  run_tasklist_labels.sh
  run_review_infra_error.sh
  run_committee_records.sh
  run_review_busy_status.sh
  run_done_hold.sh
  run_review_events.sh
  run_review_cancel_async.sh
  run_review_cancel_live.sh
  run_review_cur_task.sh
  run_review_feedback_live.sh
  run_review_isolation.sh
  run_review_no_cap_notify.sh
  run_review_process_async.sh
  run_review_process_live.sh
  run_review_switch_render.sh
  run_chatstatus_review_cycle.sh
  run_team.sh
  run_team_chat.sh
)

PASS=()
FAIL=()
run_one() {
  local s="$1"
  echo "══════════════════════════════════════════════════════"
  echo "▶ $s"
  local t0; t0=$(date +%s)
  if bash "e2e/$s" >"/tmp/base_${s%.sh}.log" 2>&1; then
    PASS+=("$s")
    echo "  ✓ $s  PASS ($(($(date +%s)-t0))s)"
  else
    FAIL+=("$s")
    echo "  ✗ $s  FAIL ($(($(date +%s)-t0))s) —— 见 /tmp/base_${s%.sh}.log 末尾"
    tail -5 "/tmp/base_${s%.sh}.log"
  fi
}

echo "########## 阶段一：SELF-START 套件（${#SELF_SUITES[@]} 个）##########"
for s in "${SELF_SUITES[@]}"; do
  [ -f "e2e/$s" ] || { echo "  ! 跳过缺失: $s"; continue; }
  run_one "$s"
done

echo
echo "########## 阶段二：run_merge_suite.sh（外部依赖型，先起 server+fake）##########"
MERGE_PORT=18120
FAKE_PORT=18998
MR_ROOT="D:/tmp/merge_suite_base_$(date +%y%m%d_%H%M%S)_$$"
mkdir -p "$MR_ROOT"

# free_port 清残留
free_port() {
  local pids
  pids=$(netstat -ano | awk -v p=":$1" '$4=="LISTENING" && $2 ~ (p "$") {print $5}' | sort -u)
  [ -z "$pids" ] && return 0
  for pid in $pids; do MSYS_NO_PATHCONV=1 taskkill /PID "$pid" /F /T >/dev/null 2>&1; done
  sleep 1
}
free_port "$MERGE_PORT"; free_port "$FAKE_PORT"

# 起服务实例
"./$SERVER_BIN" --rootDir="$MR_ROOT" --port="$MERGE_PORT" >/tmp/base_merge_srv.log 2>&1 &
SRV_PID=$!
# 起假模型（worker=FP，审计评审员 audit-reviewer=F1P）
env PORT="$FAKE_PORT" REVIEW_SCRIPT=FP 'REVIEW_SCRIPT_audit-reviewer=F1P' \
  "$NODE_BIN" e2e/fake_llm_server.js >/tmp/base_merge_fake.log 2>&1 &
FAKE_PID=$!

probe() { curl -s -m 4 --noproxy '*' -o /dev/null -w '%{http_code}' "$1" 2>/dev/null; }
ready=0
for i in $(seq 1 40); do
  [ "$(probe "http://127.0.0.1:${MERGE_PORT}/api/health")" = "200" ] && [ "$(probe "http://127.0.0.1:${FAKE_PORT}/v1/models")" = "200" ] && { ready=1; break; }
  sleep 1
done
if [ "$ready" -ne 1 ]; then
  echo "  ✗ merge 依赖未就绪：server=$(probe http://127.0.0.1:${MERGE_PORT}/api/health) fake=$(probe http://127.0.0.1:${FAKE_PORT}/v1/models)"
  MSYS_NO_PATHCONV=1 taskkill /PID "$SRV_PID" /F /T >/dev/null 2>&1
  MSYS_NO_PATHCONV=1 taskkill /PID "$FAKE_PID" /F /T >/dev/null 2>&1
  FAIL+=("run_merge_suite.sh(precheck)")
else
  echo "  ✓ merge 依赖就绪"
  if bash e2e/run_merge_suite.sh >/tmp/base_run_merge_suite.log 2>&1; then
    PASS+=("run_merge_suite.sh")
    echo "  ✓ run_merge_suite.sh PASS"
  else
    FAIL+=("run_merge_suite.sh")
    echo "  ✗ run_merge_suite.sh FAIL"
    tail -8 /tmp/base_run_merge_suite.log
  fi
  MSYS_NO_PATHCONV=1 taskkill /PID "$SRV_PID" /F /T >/dev/null 2>&1
  MSYS_NO_PATHCONV=1 taskkill /PID "$FAKE_PID" /F /T >/dev/null 2>&1
fi

echo
echo "══════════════════════════════════════════════════════"
echo "SUMMARY: PASS=${#PASS[@]} FAIL=${#FAIL[@]}"
[ ${#FAIL[@]} -gt 0 ] && { echo "FAILED: ${FAIL[*]}"; exit 1; }
echo "BASELINE_ALL_PASS"
exit 0
