#!/usr/bin/env bash
# 一键验证：E2E 测试节点的「能力」Tab 与默认工具白名单勾选。
#
# 守护的硬指标：
#   e2e 节点编辑弹窗「能力」Tab 可见；
#   工具清单里 E2E 默认工具（browser_* / 文件 / 命令 / 搜索 / 计划）默认勾选；
#   勾选集合与 E2E 默认白名单完全一致（selected 语义，非全量继承 worker 工具）。
#
# 用法：bash e2e/run_e2e_node_capability.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8391）
#   MOWEN_FAKE_PORT  假模型端口（默认 8390）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES   managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8391}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8390}"
DATA_DIR="$E2E_RUNDIR/.mowen-e2e-node-capability"

e2e_init "e2e-node-capability" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_e2ecap.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_e2ecap.log" || exit 2

# ── 3. 建 worker
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-cap")" || exit 2

# ── 4. 把该 worker 的 agent loop 重置为 E2E 模板（否则画布无 e2e 节点可验）
#    ⚠️ loopType 必须是 'e2e-test'（dao.LoopTypeE2ETest）。
#       传 'e2e' 不会报错，但 NormalizeLoopType 会静默回退 standard ——
#       画布被替换成 start/model/branch/tools/end，断言必然找不到 .rf-cnode.rf-e2e。
#    loopType=e2e-test 触发 SeedTemplateGraph → seedE2ETest 注入默认工具白名单。
#    路由：POST /api/ai/workers/:workerId/agentloop/reset
RESET_RAW="$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$E2E_PORT/api/ai/workers/$WID/agentloop/reset" \
  -H 'Content-Type: application/json' -d '{"type":"e2e-test"}')"
if ! printf '%s' "$RESET_RAW" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{const o=JSON.parse(s);if(!o||o.ok===false)process.exit(1)}catch(e){process.exit(1)}})"; then
  echo "[e2e][FATAL] 重置 E2E 模板失败，原始响应：" >&2
  printf '%s\n' "$RESET_RAW" | head -c 600 >&2
  exit 2
fi

# ── 5. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_e2e_node_capability.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "e2e_node_capability" "$RC" "$T0"
exit $RC
