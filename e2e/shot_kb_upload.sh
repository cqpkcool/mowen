#!/usr/bin/env bash
# 给「导入文档」那一格拍真浏览器截图（来源二选一改版后的肉眼验收），落到 tmp/。
# 对齐 e2e/shot_ctx_msgs.sh 的做法（同一个 harness：起假模型 + 起被测服务 + 建 worker）。
#
# 用法：bash e2e/shot_kb_upload.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8621）
#   MOWEN_FAKE_PORT  假模型端口（默认 8620）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   MOWEN_SHOT_DIR   截图输出目录（默认 <repo>/tmp）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 后必须先重新构建再跑。
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8621}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8620}"
DATA_DIR="$E2E_RUNDIR/.mowen-kb-upload-shot"

e2e_init "kb_upload_shot" || exit 2
e2e_require_bin || exit 2

e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_kb_upload_shot.log" || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_kb_upload_shot.log" || exit 2
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-kbupload-shot")" || exit 2

# 出厂画布：新 worker 的画布是空的（没有 .rf-cnode.rf-knowledge，面板入口也就无从点起）。
# 与 run_knowledge_node.sh 同一条路——reset 成 knowledge-qa 那张默认图，节点才在。
RESET_RAW="$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$E2E_PORT/api/ai/workers/$WID/agentloop/reset" \
  -H 'Content-Type: application/json' -d '{"type":"knowledge-qa"}')"
if ! printf '%s' "$RESET_RAW" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{const o=JSON.parse(s);if(!o||o.ok===false)process.exit(1)}catch(e){process.exit(1)}})"; then
  echo "[shot][FATAL] 重置为 knowledge-qa 出厂画布失败，原始响应：" >&2
  printf '%s\n' "$RESET_RAW" | head -c 600 >&2
  e2e_cleanup
  exit 2
fi

echo "[shot] 运行截图脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_FAKE_URL="http://127.0.0.1:$E2E_FPORT" \
MOWEN_SHOT_DIR="${MOWEN_SHOT_DIR:-$E2E_HERE/../tmp}" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/shot_kb_upload.js" "$WID"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[shot] 失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_kb_upload_shot.log" 25
fi

e2e_cleanup
e2e_assert_port_free "$E2E_PORT" || RC=2
e2e_assert_port_free "$E2E_FPORT" || RC=2

exit $RC
