#!/usr/bin/env bash
# 一键验证：任务行 🐛 debug-btn →「下游 LLM 请求详情」弹窗。
#
# 守护的硬指标：
#   1) 弹窗可正常渲染（不再因同名函数覆盖抛 appendChild 异常 —— 见 docs R-11）
#   2) 所有折叠区块默认收缩（见 docs R-12）
#   3) 弹窗为满屏窗体：铺满视口 / 去圆角边框 / 正文内边距与滚动未被画布规范反向清零（见 docs R-14）
#   4) console.error = 0、pageerror = 0
#
# 用法：bash e2e/run_task_debug_modal.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8389）
#   MOWEN_FAKE_PORT  假模型端口（默认 8388）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES  managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8389}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8388}"
DATA_DIR="$E2E_RUNDIR/.mowen-task-debug"

e2e_init "task-debug-modal" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型（快速档：0.2s/token × 4，保证一轮对话能迅速跑完）
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_taskdebug.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_taskdebug.log" || exit 2

# ── 3. 建 worker（新库无任务，验证脚本会自行跑一轮对话产生任务）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-taskdbg")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_task_debug_modal.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "task_debug_modal" "$RC" "$T0"
exit $RC
