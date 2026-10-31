#!/usr/bin/env bash
# 验证：定时任务面板【通用任务画布（cron 驱动）】—— CRUD + 启停 + 立即运行 + 执行记录 + 删除 主链路。
#
# 守护的硬指标（对应 2026-10-14 从「微信自动回复」面板泛化为通用 cron 任务画布）：
#   1) 更多菜单有「定时任务」入口；worker 编辑窗已彻底删掉微信页签/面板/分类（迁移 + 防复发）
#   2) 打开面板：空状态（#stEmpty 可见、#stEdit 隐藏、列表「还没有任务」）
#   3) 新建默认值就位；走 UI 建任务（填 name/cron → 选 notify 节点 → 勾选承接 worker → 保存）
#      → 落库生效，GET 详情画布含 cron_trigger + notify 节点且 notify.workerIds 含目标 worker
#   4) 启停护栏：取消启用保存 → GET enabled=false；再启用保存 → enabled=true
#   5) 立即运行 → GET runs 至少一条、triggerReason=manual；面板渲染运行记录表
#   6) 删除 → GET 列表不再含该任务；面板回到空状态
#   7) console.error = 0、pageerror = 0
#
# 说明：建 worker 用假模型（fake_llm），仅验证「面板 → 后端 CRUD/启停/运行接口 → UI 回显」这条主链路；
#      真正的周期触发由后端 schedule.Scheduler 在进程内定时扫描，不在本套件覆盖（见 src/internal/schedule/）。
#
# 用法：bash e2e/run_scheduled_tasks.sh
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
DATA_DIR="$E2E_RUNDIR/.mowen-scheduled-tasks"

e2e_init "scheduled-tasks" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型（监听本身与对话无关，但建 worker 需要合法 modelConfig）
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_tasks.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_tasks.log" || exit 2

# ── 3. 建 worker（verify 脚本会在面板里把它选成「承接回复的 worker」）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-tasks")" || exit 2

# ── 4. 跑 Playwright 验证（真实菜单点击 + 面板按钮 + 接口交叉校验）
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_scheduled_tasks.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "scheduled_tasks" "$RC" "$T0"
exit $RC
