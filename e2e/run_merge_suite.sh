#!/usr/bin/env bash
# merge_* 系列 e2e 一键回归入口。
#
# 为什么需要它：服务端没有任何 seeding 逻辑，而 merge_lifecycle / merge_smoke /
# merge_studio_crud 依赖固定员工名（员工X / 员工A-无团队 / 员工B-有团队）。此前这三
# 个脚本因数据集里没有对应 worker 而长期未执行（只在有外部 setup 脚本造过数据的实例
# 上跑通过）。本脚本先跑 seed 建出员工，再按依赖顺序执行各用例，并把 B 的工作室重建
# 回来 —— 因为 merge_studio_crud 结尾会把「工作室B」删掉，直接重跑会失败。
#
# 用法（需在已启动的服务实例上跑）：
#   MERGE_PORT=18120 FAKE_PORT=18998 bash e2e/run_merge_suite.sh
# 退出码：全部通过 0；任一失败 1（失败用例名列在末尾 SUMMARY 里）。
#
# 前置两个进程：
#   1) 服务实例（MERGE_PORT）—— 任意数据集均可，seed 步骤会自愈建出所需员工；
#   2) 可控假模型端点（FAKE_PORT）—— 第 5 步 full_audit 的评审闭环依赖它。
#      启动（变量名带连字符不是合法 shell 标识符，必须用 env 'K=V' 形式）：
#        env PORT=18998 REVIEW_SCRIPT=FP 'REVIEW_SCRIPT_audit-reviewer=F1P' \
#            "$NODE_BIN" e2e/fake_llm_server.js
#      注意其 FAIL 计数器是**按 model 分别**计数的，重跑验证前需重启端点才能重新拿到「首轮 FAIL」。

set -u
MERGE_PORT="${MERGE_PORT:-18120}"
FAKE_PORT="${FAKE_PORT:-18998}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

# ---------- 前置检查：两个依赖进程是否可达 ----------
# 注意 --noproxy '*'：本机 curl 会被系统代理拦截，拿到的 502 不是服务真实状态。
# 连接失败时 curl 的 -w 本身就会输出 000，无需再 fallback（否则会拼成 000000）
probe() { curl -s -m 4 --noproxy '*' -o /dev/null -w '%{http_code}' "$1" 2>/dev/null; }

PRECHECK_FAIL=0
code=$(probe "http://127.0.0.1:${MERGE_PORT}/api/health")
if [ "$code" != "200" ]; then
  echo "✗ 服务实例不可达: 127.0.0.1:${MERGE_PORT} (HTTP=${code})"
  echo "  启动: ./bin/server_real.exe --rootDir=<dir> --port=${MERGE_PORT}"
  PRECHECK_FAIL=1
fi
code=$(probe "http://127.0.0.1:${FAKE_PORT}/v1/models")
if [ "$code" != "200" ]; then
  echo "✗ 假模型端点不可达: 127.0.0.1:${FAKE_PORT} (HTTP=${code})"
  echo "  启动: PORT=${FAKE_PORT} REVIEW_SCRIPT=FP ${NODE_BIN} e2e/fake_llm_server.js"
  echo "  （第 5 步 full_audit 的评审闭环依赖它；未启动时该用例会静默失败，故此处提前拦下）"
  PRECHECK_FAIL=1
fi
if [ "$PRECHECK_FAIL" -ne 0 ]; then
  echo
  echo "SUMMARY: PRECHECK_FAIL —— 依赖进程未就绪，未执行任何用例"
  exit 1
fi
echo "前置检查通过：服务实例 ${MERGE_PORT} + 假模型 ${FAKE_PORT} 均可达"
echo

FAILED=()
note_fail() { FAILED+=("$1"); }

run_case() {
  local name="$1"; shift
  echo "──────── $name"
  if "$NODE_BIN" "$@" 2>&1 | tail -3; then
    :
  else
    note_fail "$name(exit!=0)"
  fi
}

echo "== 0. 种子数据 =="
if MERGE_PORT="$MERGE_PORT" "$NODE_BIN" e2e/seed_merge_workers.js 2>&1 | tail -1 | grep -q SEED_OK; then
  echo "   seed: OK"
else
  echo "   seed: FAIL"; note_fail "seed"
fi

echo "== 1. 生命周期（员工X：创建→三 tab→编辑→删除）=="
MERGE_PORT="$MERGE_PORT" "$NODE_BIN" e2e/merge_lifecycle.js 2>&1 | grep -q LIFECYCLE_OK \
  && echo "   lifecycle: OK" || { echo "   lifecycle: FAIL"; note_fail "lifecycle"; }

echo "== 2. 冒烟（员工A无团队 / 员工B有团队 切换）=="
MERGE_PORT="$MERGE_PORT" "$NODE_BIN" e2e/merge_smoke.js 2>&1 | grep -q MERGE_SMOKE_OK \
  && echo "   smoke: OK" || { echo "   smoke: FAIL"; note_fail "smoke"; }

echo "== 3. 可见性（有工作室时创建按钮应隐藏）=="
PORT="$MERGE_PORT" "$NODE_BIN" e2e/merge_visibility_audit.js >/dev/null 2>&1 \
  && echo "   visibility: OK" || { echo "   visibility: FAIL"; note_fail "visibility"; }

echo "== 4. 多员工切换边界 =="
PORT="$MERGE_PORT" "$NODE_BIN" e2e/merge_switch_audit.js >/dev/null 2>&1 \
  && echo "   switch: OK" || { echo "   switch: FAIL"; note_fail "switch"; }

echo "== 5. 全流程审计（含评审闭环，需假模型 $FAKE_PORT）=="
PORT="$MERGE_PORT" FAKE_PORT="$FAKE_PORT" "$NODE_BIN" e2e/merge_full_audit.js 2>&1 | grep -q '"backToEmpty": true' \
  && echo "   full_audit: OK" || { echo "   full_audit: FAIL"; note_fail "full_audit"; }

echo "== 6. 重建 B 的工作室（上一步 crud 会删掉它）=="
MERGE_PORT="$MERGE_PORT" "$NODE_BIN" e2e/seed_merge_workers.js >/dev/null 2>&1

echo "== 7. 工作室编辑/删除（员工B）=="
MERGE_PORT="$MERGE_PORT" "$NODE_BIN" e2e/merge_studio_crud.js 2>&1 | grep -q STUDIO_CRUD_OK \
  && echo "   crud: OK" || { echo "   crud: FAIL"; note_fail "crud"; }

echo
if [ ${#FAILED[@]} -eq 0 ]; then
  echo "SUMMARY: ALL_PASS (7/7)"
  exit 0
fi
echo "SUMMARY: FAIL -> ${FAILED[*]}"
exit 1
