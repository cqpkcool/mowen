#!/usr/bin/env bash
# 一键验证：任务行 📊 trace-btn →「逐轮明细」弹窗（#traceModal）模型节点提交参数对照。
#
# 守护的硬指标：
#   1) agentloop 画布路径下 model 节点的 nodeRun 带 requestJson.messages（提交前即时落库）
#   2) 逐轮明细模型节点渲染「流入数据（提交消息）/ 节点配置 / 流出数据」——
#      数据回退自 request_json / response_json（round_traces 画布路径不写）
#   3) 不再出现「上一节点输出」错位子块（本节点产出已在流出数据展示）
#   4) console.error = 0、pageerror = 0
#
# 用法：bash e2e/run_round_detail.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8379）
#   MOWEN_FAKE_PORT  假模型端口（默认 8378）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8379}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8378}"
DATA_DIR="$E2E_RUNDIR/.mowen-round-detail"

e2e_init "round-detail" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型（快速档：0.2s/token × 4）
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_rounddetail.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_rounddetail.log" || exit 2

# ── 3. 建 worker（新库无任务，验证脚本会自行跑一轮对话产生 node_runs）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-rounddetail")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_round_detail.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "round_detail" "$RC" "$T0"
exit $RC
