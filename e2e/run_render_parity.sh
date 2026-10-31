#!/usr/bin/env bash
# 一键验证：「实时渲染流 = 刷新渲染流」终态同构（docs/render-stream-consistency.md §7）。
#
# 命题不是「刷新后还能看」，而是更强的一条：done 收口后的 #chatBody 与 reload 后由
# chat-history 重建的 #chatBody，**结构签名序列完全相等**（气泡/轨迹行/工具卡/推理行，
# 按 DOM 顺序逐个 token 比对）。跑真画布 + 真工具调用（write_file → run_terminal_cmd），
# 因为分歧恰好长在 tools 节点的折叠卡上（D1）与推理摘要口径上（D3）。
#
# 用法：bash e2e/run_render_parity.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8431）
#   MOWEN_FAKE_PORT  假模型端口（默认 8430）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）⚠️ 本脚本不 go build，改过后先自己构建
#   NODE_BIN / NODE_MODULES   managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8431}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8430}"
DATA_DIR="$E2E_RUNDIR/.mowen-render-parity"

e2e_init "render-parity" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型：必须会发真工具调用（fake_llm.js 永远不会调工具，测不到 tools 折叠卡）
export MOWEN_CANVAS_NODE="$E2E_NODE_BIN"
e2e_start_fake "$E2E_HERE/fake_llm_canvas.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_parity.log" || exit 2

# ── 2. 被测服务（新数据目录 ⇒ 出厂画布按播种规则新建）
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_parity.log" || exit 2

# ── 3. 建 worker
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-parity")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_render_parity.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "render_parity" "$RC" "$T0"
exit $RC
