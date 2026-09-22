#!/usr/bin/env bash
# 一键验证：前端三条热路径的「工作量上界」（J② 推理重写 / J③ 每 token 强制回流 / J⑤ 拖拽期全量压线检测）。
#
# 本套件断言的不是功能，而是**为了得到结果干了多少活**：全量重写次数、强制回流次数、
# 节点查找次数。上界一律写成「修好后应当是什么样」，所以在未修代码上它必须是红的。
#
# 用法：bash e2e/run_ui_budget.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8419）
#   MOWEN_FAKE_PORT  假模型端口（默认 8418）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES   managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8419}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8418}"
DATA_DIR="$E2E_RUNDIR/.mowen-ui-budget"

e2e_init "ui_budget" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：必须能推 reasoning_content（其余假模型都只发 content，那条路径根本没被跑过）
#        参数：R 推理帧数 · HOLD 推完后挂多久再收尾
e2e_start_fake "$E2E_HERE/fake_llm_burst.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_burst.log" 160 700 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_ui_budget.log" || exit 2

# ── 3. 建 worker（出厂默认画布：J⑤ 要真拖拽它上面的节点）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-uibudget")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_E2E_FAKE="http://127.0.0.1:$E2E_FPORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_ui_budget.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "ui_budget" "$RC" "$T0"
exit $RC
