#!/usr/bin/env bash
# 一键验证：上下文压缩节点的画布面板（拖拽建节点 → 十项参数渲染 → 覆写落库 → 回显 → 撤销覆写）。
#
# 守护的硬指标（详见 verify_compact_panel.js 头部注释）：
#   1) 调色板恰好一个 compact 项，且能真拖到画布上建出节点
#   2) 「配置」Tab 把 10 个 ai.context.* 压缩参数逐项渲染成带量程的输入框，
#      占位符写的「留空 = 全局 X」必须等于后端真实默认值
#   3) 一个都不填 → 落库只剩 mode；填两项 → 恰好多出那两项（留空绝不发 0，发 0 等于关掉护栏）
#   4) 重开编辑器能回显已存覆写；清空一个框 = 撤销该覆写而不是写 0
#
# 用法：bash e2e/run_compact_panel.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8407）
#   MOWEN_FAKE_PORT  假模型端口（默认 8406）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件，
#    否则测的是旧页面（假通过）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8407}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8406}"
DATA_DIR="$E2E_RUNDIR/.mowen-compact-panel"

e2e_init "compact_panel" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：本套件不跑真实压缩（detect 零副作用、也不调模型），只需要模型端点存在
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_compact.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_compact_panel.log" || exit 2

# ── 3. 建 worker（默认画布自带 start/model/end，够校验通过；压缩节点由拖拽现建）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-compact")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_compact_panel.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "compact_panel" "$RC" "$T0"
exit $RC
