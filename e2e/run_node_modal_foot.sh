#!/usr/bin/env bash
# 一键验证：节点编辑弹窗底部「保存」按钮在两档视口下都完整可见、可点。
#
# 守护的硬指标（详见 verify_node_modal_foot.js 头部注释）：
#   1) .modal-box 的子元素恰为 modal-head / modal-body / modal-foot 三行（顺序一致）
#      —— 少一个闭合标签时浏览器会把 foot 认作 body 的子孙，结构一眼可辨
#   2) .modal-body 只有一个子元素 .al-tabs（foot 没被塞进来），.al-tabs 内部只剩 bar + panels
#   3) 保存按钮矩形四条边都不越出 .modal-box（1px 容差），且不越出视口
#   4) 覆盖面：画布上每种节点 × 每个可见 Tab × 1400×900 / 1280×720 各扫一遍
#      （本缺陷只在内容高的 Tab 上露头，只测一个节点必然假通过）
#
# 用法：bash e2e/run_node_modal_foot.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8409）
#   MOWEN_FAKE_PORT  假模型端口（默认 8408）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件，
#    否则测的是旧页面（假通过）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8409}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8408}"
DATA_DIR="$E2E_RUNDIR/.mowen-node-modal-foot"

e2e_init "node_modal_foot" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：本套件不跑任何节点，起它只为与其它画布套件同一套端口隔离口径
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_node_modal.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_node_modal.log" || exit 2

# ── 3. 建 worker（用出厂默认画布：本套件要扫的正是出厂那几种节点）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-modalfoot")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_node_modal_foot.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "node_modal_foot" "$RC" "$T0"
exit $RC
