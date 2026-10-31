#!/usr/bin/env bash
# 一键验证：围栏代码块右上角悬停出「复制 / 下载」（聊天气泡 + md 全屏预览两条面）。
#
# 守护的硬指标（详见 verify_md_code_tools.js 头部注释）：
#   1) md() 的结构不变量：.md-code 包裹层，pre 与工具条同级（参照点不能落在会横向滚动的 pre 上）
#   2) 工具条只属于代码块，mermaid 图卡一个按钮都不长
#   3) 平时 opacity 0 + pointer-events none，悬停才显形
#   4) 复制进系统剪贴板的文本逐字等于围栏原文（实体不被二次解码 / 二次转义）
#   5) 下载文件名按 data-lang 取后缀，认不出的一律 .txt，内容逐字相等
#   6) console.error = 0、pageerror = 0
#
# 用法：bash e2e/run_md_code_tools.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8442）
#   MOWEN_FAKE_PORT  假模型端口（默认 8441）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）⚠️ 本脚本不 go build
#   NODE_BIN / NODE_MODULES  managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8442}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8441}"
DATA_DIR="$E2E_RUNDIR/.mowen-md-code-tools"

e2e_init "md-code-tools" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：流式吐「带语言围栏 + 不带语言围栏 + mermaid 围栏」的回答
e2e_start_fake "$E2E_HERE/fake_llm_code.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_code.log" 37 20 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_md_code_tools.log" || exit 2

# ── 3. 建 worker
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-md-code")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_md_code_tools.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "md_code_tools" "$RC" "$T0"
exit $RC
