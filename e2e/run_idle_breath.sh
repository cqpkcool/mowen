#!/usr/bin/env bash
# 一键验证：「进程被杀的运行」重启后不得残留呼吸节点（docs/render-stream-consistency.md D9）。
#
# 场景：正常跑完一轮 → 发一条模型吊住的消息 → 呼吸节点出现后 taskkill 直杀服务进程
# （recorder.Finish 的 defer 没机会跑，库里留下 status=1 的轨迹行）→ 重启同数据目录 →
# 刷新页面 → 断言零呼吸。修复两侧各一枚守卫：启动清扫 settleStaleTraceRunning（数据层）
# 与 dedupeRunningTraceHighlights 的空闲清零（展示层）。
#
# ⚠️ 本脚本不 go build：改过后先 `cd src && go build -o ../server.exe ./cmd/server`。
#   用法：bash e2e/run_idle_breath.sh
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8453}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8452}"
DATA_DIR="$E2E_RUNDIR/.mowen-idle-breath"

e2e_init "idle-breath" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型：非流式分支吊 90s（够杀进程+重启一个来回），用户消息含 SLOW 才吊
e2e_start_fake "$E2E_HERE/fake_llm_hold.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_idle.log" 90000 || exit 2

# ── 2. 被测服务（新数据目录；浏览器全程在场，杀进程由 node 脚本自己做）
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_idle_breath.log" || exit 2

# ── 3. 建 worker
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-idlebreath")" || exit 2

# ── 4. 跑 Playwright 验证（含硬杀与重启两段舞）
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_E2E_FAKE_PORT="$E2E_FPORT" \
MOWEN_E2E_BIN="$E2E_BIN" \
MOWEN_E2E_DATA="$(cygpath -w "$DATA_DIR" 2>/dev/null || echo "$DATA_DIR")" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_idle_breath.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "idle_breath" "$RC" "$T0"
exit $RC
