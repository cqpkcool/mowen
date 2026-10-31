#!/usr/bin/env bash
# 验证：worker 编辑窗「微信监听 启动/停止」按钮 + 状态显示完整链路。
#
# 守护的硬指标（对应前一轮 activation 改造）：
#   1) worker 运行参数启用微信(weChatEnabled)后，弹窗显示「微信监听」行与启动/停止按钮
#   2) 点「启动监听」→ 按钮文案变「停止监听」、状态文案「监听运行中（本 worker 承接回复）」，
#      且 GET /api/ai/workers/:id/wechat/status 返回 running=true / mine=true / runningOn=本 worker
#   3) 点「停止监听」→ 文案「未启动」、GET status running=false
#   4) console.error = 0、pageerror = 0
#
# 说明：微信 companion 走 mock 模式（无需真机微信桌面端），仅验证「激活模型」前端按钮与后端
#       Manager 启停接线；真机截屏/OCR 路径代码的接线由 unit test 覆盖，无法在此无头环境实测。
#
# 用法：bash e2e/run_wechat_listener.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8369）
#   MOWEN_FAKE_PORT  假模型端口（默认 8368）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES  managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh" 2>/dev/null \
  || source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8369}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8368}"
DATA_DIR="$E2E_RUNDIR/.mowen-wechat-listener"

e2e_init "wechat-listener" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型（微信监听与对话无关，但建 worker 需要合法 modelConfig）
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_wechat.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_wechat.log" || exit 2

# ── 3. 建 worker（verify 脚本会再 PUT 运行参数启用微信）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-wechat")" || exit 2

# ── 4. 跑 Playwright 验证（真实 UI 按钮 + 状态显示 + 接口交叉校验）
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_wechat_listener.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "wechat_listener" "$RC" "$T0"
exit $RC
