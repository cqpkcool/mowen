#!/usr/bin/env bash
# 一键验证：执行轨迹 UI（嵌入回复前 · 极简折叠）。
#
# 守护的硬指标：
#   1) 轨迹容器嵌在助手回复气泡之前（不再独立置顶 banner / 末尾卡片）
#   2) 每条节点按节点名折叠展开，箭头控制，默认极简折叠
#   3) 条件分支命中详情、运行呼吸动效、dock「执行轨迹」面板已移除（不重复镜像）
#   4) console.error = 0、pageerror = 0
#
# 用法：bash e2e/run_verify_trace.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8385）
#   MOWEN_FAKE_PORT  假模型端口（默认 8384）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES  managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8385}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8384}"
DATA_DIR="$E2E_RUNDIR/.mowen-verify-trace"

e2e_init "verify-trace" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型（快速档：0.2s/token × 4）
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_verifytrace.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_verifytrace.log" || exit 2

# ── 3. 建 worker（验证脚本会自行在页面内注入合成轨迹事件）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-verifytrace")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_trace.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "verify_trace" "$RC" "$T0"
exit $RC
