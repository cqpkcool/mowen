#!/usr/bin/env bash
# 一次性截图：对比「执行工具」行头箭头与极简工具行箭头的真实渲染。用完即弃的辅助脚本。
# 刻意不进 run_all.sh 默认序列：全文零条断言，只产出 caret_compare.png 给人眼看；
# 且默认端口 8393/8392 与已注册的 model_retry 撞 —— 要转正得先换端口。
# （出处：src/internal/web/e2e_registry_fence_test.go 的 standaloneSuites 名单，两边同改。）
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8393}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8392}"
DATA_DIR="$E2E_RUNDIR/.mowen-shot-caret"

e2e_init "shot-caret" || exit 2
e2e_require_bin || exit 2

e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_shotcaret.log" 200 4 || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_shotcaret.log" || exit 2

MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_E2E_OUT="$E2E_RUNDIR/caret_compare.png" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/shot_caret.js"
RC=$?

e2e_cleanup
e2e_assert_port_free "$E2E_PORT" || RC=2
e2e_assert_port_free "$E2E_FPORT" || RC=2
exit "$RC"
