#!/usr/bin/env bash
# 一键验证：「忙时发出去的那条不本地渲染、不丢失，终态每条用户气泡恰好 1 个」。
#
# 本套件的核心命题不是「气泡最终出现了」，而是「气泡【恰好出现一次】」——
# 真正的失败模式是双渲染（本地 + 补渲染又来一次）或双丢失，二者都被 domHas 的
# indexOf 掩盖（详见 docs/frontend-e2e-analysis.md §3.3）。
#
# 机制现况（2026-09-22 本地待发队列）：本页忙时提交不发请求，改由队列在上一条结束后自动推送；
# 服务端排队提示 notice 只剩「另一个客户端在本页忙时提交」这条触发路径，套件用一发跨客户端提交钉住它。
#
# 用法：bash e2e/run_defer_render.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8399）
#   MOWEN_FAKE_PORT  假模型端口（默认 8398）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES   managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

# ── 套件专属配置（其余全部由 harness 负责）
E2E_PORT="${MOWEN_E2E_PORT:-8399}"      # 与另两个套件错开（默认端口冲突曾导致 RN-2）
E2E_FPORT="${MOWEN_FAKE_PORT:-8398}"
DATA_DIR="$E2E_RUNDIR/.mowen-defer-render"   # 数据目录按套件隔离（SQLite 单连接）

e2e_init "defer-render" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型（SLOW → 1.5s/token×6，用于制造「worker 忙」窗口）
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_defer.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_defer.log" || exit 2

# ── 3. 建 worker
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-defer")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_defer_render.js" "$WID"
RC=$?

# ── 5. 收尾：先杀进程，再断言端口真的释放了（P0-1 第 3 层防护）
e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "defer_render" "$RC" "$T0"
exit $RC
