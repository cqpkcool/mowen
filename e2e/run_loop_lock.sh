#!/usr/bin/env bash
# 一键验证：Agent Loop 画布「运行中：只读」锁跟随实时运行态（弹窗开一次不重开）。
#
# 守护的硬指标（详见 verify_loop_lock.js 头部注释）：
#   1) 空闲画布打开时横幅不可见、四个编辑按钮可见
#   2) 聊天任务在飞时（不重开弹窗）横幅自己出现、编辑按钮自己消失
#   3) 停止后横幅自己消失，且服务端 agentloop.status 回到 idle
#   4) 全程 .rf-cv-readonly 只有 1 个、console.error / pageerror 为 0
#
# 用法：bash e2e/run_loop_lock.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8405）
#   MOWEN_FAKE_PORT  假模型端口（默认 8404）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8405}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8404}"
DATA_DIR="$E2E_RUNDIR/.mowen-loop-lock"

e2e_init "loop_lock" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：非流式也会滞留，保证「画布上有在飞 run」的窗口够长
e2e_start_fake "$E2E_HERE/fake_llm_hold.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_hold.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_loop_lock.log" || exit 2

# ── 3. 建 worker
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-looplock")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_loop_lock.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "loop_lock" "$RC" "$T0"
exit $RC
