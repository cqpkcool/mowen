#!/usr/bin/env bash
# 验证：工作流面板【无任值守的画布】—— CRUD + 启停 + 立即运行 + 执行记录 + 删除 主链路。
#
# 守护的硬指标（对应从定时任务面板泛化的「通用画布」同构实现）：
#   1) 更多菜单有「工作流」入口
#   2) 打开面板：空状态（#wfEmpty 可见、#wfEdit 隐藏、列表「还没有工作流」）
#   3) 新建默认值就位；走 UI 建工作流（填 name → 从右侧节点面板加 开始+模型思考+结束 → 保存）
#      → 落库生效，GET 详情画布含 wf_start + wf_model + wf_end 节点
#   4) 启停护栏：取消启用保存 → GET enabled=false；再启用保存 → enabled=true
#   5) 立即运行 → GET runs 至少一条、triggerReason=manual；面板渲染运行记录表
#   6) 删除 → GET 列表不再含该工作流；面板回到空状态
#   7) console.error = 0、pageerror = 0
#
# 真正的周期触发由后端 workflow.Scheduler 在进程内定时扫描，不在本套件覆盖。
#
# 用法：bash e2e/run_workflow.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8359）
#   MOWEN_FAKE_PORT  假模型端口（默认 8358）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh" 2>/dev/null \
  || source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8359}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8358}"
DATA_DIR="$E2E_RUNDIR/.mowen-workflow"

e2e_init "workflow" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型（建 worker 需要合法 modelConfig；工作流逻辑本身不依赖模型）
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_workflow.log" 200 4 || exit 2

# ── 2. 被测服务（启动即空列表：wipe 上次运行遗留的 .mowen 数据，确保不残留旧版播种的内置工作流）
rm -rf "$DATA_DIR"
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_workflow.log" || exit 2

# ── 3. 建 worker（verify 脚本靠它落进应用主上下文；工作流面板自身不依赖它）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-workflow")" || exit 2

# ── 4. 跑 Playwright 验证（真实菜单点击 + 面板按钮 + 接口交叉校验）
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_workflow.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "workflow" "$RC" "$T0"
exit $RC
