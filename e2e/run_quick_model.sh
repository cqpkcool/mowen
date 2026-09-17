#!/usr/bin/env bash
# 验证：快捷模型选择器按当前 worker 配置的 LLM 端点拉取实时模型列表。
#
# 用法：bash e2e/run_quick_model.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8383）
#   MOWEN_FAKE_PORT  假模型端口（默认 8382）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES   managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh" 2>/dev/null \
  || source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8383}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8382}"
DATA_DIR="$E2E_RUNDIR/.mowen-quick-model"

e2e_init "quick-model" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型（带 /v1/models）
e2e_start_fake "$E2E_HERE/fake_llm_with_models.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_quick_model.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_quick_model.log" || exit 2

# ── 3. 建 worker
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-quick-model")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_quick_model.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "quick_model" "$RC" "$T0"
exit $RC
