#!/usr/bin/env bash
# 一键验证：聊天区整块重建（renderHistory）时，用户气泡角色与实时轨迹都不被画坏。
#
# 守护的硬指标（对应用户截图「运行中只剩两串我自己发的那句话、轨迹整段不见」）：
#   1) 恢复暂存的用户消息渲染成【用户】气泡，且连续重建不增长（旧缺陷：锚点不带 role，
#      被 renderMessage 默认成 assistant，且渲染时回写锚点 → 每轮重建多两条）
#   2) run 在飞时重建后：Trace 与脱离文档的 live wrap 解绑、S.live 作废、事件缓冲保留
#     （旧缺陷：孤儿 wrap 仍被当挂载点，delta 写进看不见的节点；下一轮 round 帧的
#      finish() 把缓冲清空 → 本轮轨迹永久丢失，只有刷新才恢复）
#   3) 重建后本轮只剩纯工具节点时，node_run 帧自己能把轨迹重挂回来
#   4) 按轮切块以 node_run 帧的 round 为准：3 轮 = 3 块、同一次执行只有一个节点行
#     （旧缺陷：意图路由画布入口节点只跑第 1 轮，靠「入口节点名重出现」猜边界猜不出来）
#   5) 帧不带 round 时「入口节点重执行」兜底仍能切开（老数据口径）
#   6) pageerror = 0、console.error = 0
#
# 用法：bash e2e/run_chat_rebuild.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8401）
#   MOWEN_FAKE_PORT  假模型端口（默认 8400）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES  managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8401}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8400}"
DATA_DIR="$E2E_RUNDIR/.mowen-chat-rebuild"

e2e_init "chat-rebuild" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型（本套件不跑真实对话，只为 worker 配置提供一个可用的模型端点）
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_chatrebuild.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_chatrebuild.log" || exit 2

# ── 3. 建 worker（验证脚本在页面内直接注入合成帧与重建调用）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-chatrebuild")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_chat_rebuild.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "chat_rebuild" "$RC" "$T0"
exit $RC
