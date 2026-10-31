#!/usr/bin/env bash
# 给「上下文消息管理」功能拍两张真浏览器截图（列表视图 + 编辑态视图），
# 落到 tmp/，方便人工肉眼确认 UI。对齐上一期 devenv_paths_shot.png 的做法。
#
# 用法：bash e2e/shot_ctx_msgs.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8617）
#   MOWEN_FAKE_PORT  假模型端口（默认 8616）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   MOWEN_SHOT_DIR   截图输出目录（默认 <repo>/tmp）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 后必须先重新构建再跑。
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8617}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8616}"
DATA_DIR="$E2E_RUNDIR/.mowen-ctx-msgs-shot"

e2e_init "ctx_msgs_shot" || exit 2
e2e_require_bin || exit 2

e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_ctx_msgs_shot.log" || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_ctx_msgs_shot.log" || exit 2
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-ctxmsgs-shot")" || exit 2

echo "[shot] 运行截图脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_FAKE_URL="http://127.0.0.1:$E2E_FPORT" \
MOWEN_SHOT_DIR="${MOWEN_SHOT_DIR:-$E2E_HERE/../tmp}" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/shot_ctx_msgs.js" "$WID"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[shot] 失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_ctx_msgs_shot.log" 25
fi

e2e_cleanup
e2e_assert_port_free "$E2E_PORT" || RC=2
e2e_assert_port_free "$E2E_FPORT" || RC=2

exit $RC
