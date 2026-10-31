#!/usr/bin/env bash
# 一键验证：上下文消息管理那一族（编辑 / 移出 / 彻底删除 / 新增）在真浏览器 + 真进程下全链路可用。
#
# 对应需求：用量面板「上下文消息」入口 → 弹窗对本会话仍在上下文里的消息行做四种操作，
# 每个写操作都真的改写 messages 表并同批重算面板读数（不是假按钮）。
#
# 读面：用量面板悬停窗体里的「上下文消息」按钮（#ctxGaugePop 内的 .ctx-msgs-btn）是唯一入口，
# 弹窗本体是 #ctxMsgsModal（静默追加到 body，由 .fullscreen-modal 同族统一样式）。
#
# 用法：bash e2e/run_ctx_msgs.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8617）
#   MOWEN_FAKE_PORT  假模型端口（默认 8616）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件（否则测旧页面）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8617}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8616}"
DATA_DIR="$E2E_RUNDIR/.mowen-ctx-msgs"

e2e_init "ctx_msgs" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型（非流式，basic 那一版正好造出 user+assistant 真实消息）
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_ctx_msgs.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_ctx_msgs.log" || exit 2

# ── 3. 建 worker（配置指向假模型）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-ctxmsgs")" || exit 2

# ── 4. 跑 Playwright 验证（对话与四种写操作都在验证脚本里通过 HTTP / 浏览器驱动）
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_FAKE_URL="http://127.0.0.1:$E2E_FPORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_ctx_msgs.js" "$WID"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_ctx_msgs.log" 25
  echo "[e2e] 附假模型收到的请求："
  curl -s -m 3 --noproxy '*' "http://127.0.0.1:$E2E_FPORT/__log" | head -c 800
  echo
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "ctx_msgs" "$RC" "$T0"
exit $RC
