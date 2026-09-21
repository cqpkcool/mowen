#!/usr/bin/env bash
# 一键验证：mermaid 走 vendor dagre 布局（md 全屏预览 + 聊天气泡两条轨）。
#
# 守护的硬指标（详见 verify_mermaid_preview.js 头部注释）：
#   1) /vendor/mermaid.min.js 可下发（200 / js / gzip）
#   2) 内置手写 SVG 先兜底，随后被 mermaid 的 dagre 产物整块替换（不叠加、不空白）
#   3) 深色预览配色真的落到节点 / 文字 / 连线 / 箭头 / 边标签底衬上
#   4) 气泡侧同一段图也是 dagre 产物，且没被深色作用域污染
#   5) console.error = 0、pageerror = 0
#
# 用法：bash e2e/run_mermaid_preview.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8403）
#   MOWEN_FAKE_PORT  假模型端口（默认 8402）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES  managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8403}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8402}"
DATA_DIR="$E2E_RUNDIR/.mowen-mermaid-preview"

e2e_init "mermaid-preview" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：流式吐一段含 ```mermaid 围栏的回答（气泡侧要有真实流式文本可渲染）
e2e_start_fake "$E2E_HERE/fake_llm_mermaid.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_mermaid.log" 37 35 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_mermaid_preview.log" || exit 2

# ── 3. 建 worker
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-mermaid")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_mermaid_preview.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "mermaid_preview" "$RC" "$T0"
exit $RC
