#!/usr/bin/env bash
# 一键验证：上下文压缩后，「防失忆注入块」是否真的留在模型上下文里。
#
# 对应事故根因（2026-09-10）：压缩把「我刚创建了哪个文件」一并摘要掉 →
# 模型失忆 → 把工作区里自己刚产出的文件当成「不存在」→ 从头重建整个交付物。
# 本套件断言压缩后上下文同时携带 [历史摘要] / [原始需求] / [工作台账]。
#
# ⚠️ 层级说明：本套件是【集成测试】而非浏览器 e2e——断言的是压缩器产物本身，
#    不打浏览器（详见 docs/frontend-e2e-analysis.md §1.2 / §3.8 B-2）。
#
# 用法：bash e2e/run_compaction_ledger.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8395，与另两个套件错开）
#   MOWEN_FAKE_PORT  假模型端口（默认 8394）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES   managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8395}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8394}"
DATA_DIR="$E2E_RUNDIR/.mowen-compaction"
# ⚠️ 这一层 .mowen 是 e2e_start_server 显式递出去的 --rootDir（"$dir/.mowen"），不是 cwd 的
#    副作用 —— 产品的缺省根现在钉在 exe 所在目录，靠 cwd 推不出这份路径。
#    少这一层就扫不到事件（见 lib/harness.sh 里那段注释）。
DEBUG_DIR="$DATA_DIR/.mowen/debug"

e2e_init "compaction-ledger" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型（压缩场景专用）
e2e_start_fake "$E2E_HERE/fake_llm_compaction.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_compaction.log" || exit 2

# ── 2. 被测服务（MOWEN_DEBUG_LOG=1 打开压缩事件落盘）
# 调试日志按 session 落盘，先清掉上一轮残留，避免整目录扫描混入历史会话
rm -rf "$DEBUG_DIR"
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_compaction.log" MOWEN_DEBUG_LOG=1 || exit 2

# ── 3. 建 worker（压缩预算在 verify 脚本里通过 PUT /config 覆盖）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-compact")" || exit 2

# ── 4. 跑验证脚本
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_FAKE_URL="http://127.0.0.1:$E2E_FPORT" \
MOWEN_E2E_DEBUG="$DEBUG_DIR" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_compaction_ledger.js" "$WID"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 失败，附服务端日志尾部："
  tail -20 "$E2E_RUNDIR/server_compaction.log"
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "compaction_ledger" "$RC" "$T0"
exit $RC
