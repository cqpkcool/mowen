#!/usr/bin/env bash
# e2e 统一入口：串行跑全部套件，输出汇总表，单一退出码（便于挂 CI）。
#
# 用法：bash e2e/run_all.sh [套件名...]
#   bash e2e/run_all.sh                       # 全跑
#   bash e2e/run_all.sh defer_render          # 只跑指定套件
#   bash e2e/run_all.sh frontend_diag compaction_ledger
#
# 为什么串行而不是并发（见 docs/frontend-e2e-analysis.md §4.6）：
#   1. 三个套件都操作本机的 SQLite 单连接 worker.db，并发写会 database is locked；
#   2. 每个套件都要独占一组端口，并发必然有人 bind 失败；
#      而 bind 失败后就绪探测仍会成功（打到别人的服务）→ 假阳性。
#
# 退出码：0=全部通过 · 1=至少一个套件断言失败 · 2=环境/脚本异常或孤儿残留
# shellcheck source=lib/harness.sh
_e2e_all_src="${BASH_SOURCE[0]}"
[ "$_e2e_all_src" = "${_e2e_all_src%/*}" ] && _e2e_all_src="./$_e2e_all_src"
source "$(cd "${_e2e_all_src%/*}" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

HERE="$E2E_HERE"

# 套件名 → 脚本  （默认端口已在各脚本内错开：8399/8398 · 8397/8396 · 8395/8394）
#
# ui_budget 排在最后：它断言的是「工作量上界」，与功能套件正交 —— 功能全绿但把热路径改回
# 每 token 全量重写，只有这一套会红。J②③⑤ 修好前它按设计是红的（红才证明通道有牙），
# 所以当初只允许点名跑；现已修绿（25 PASS / 0 FAIL），故按原计划挪进默认顺序。
SUITES="harness_selfcheck defer_render frontend_diag compaction_ledger model_retry e2e_canvas_topology e2e_node_capability task_debug_modal verify_trace chat_rebuild quick_model image_preview round_detail mermaid_preview branch_pop task_revert loop_lock compact_panel node_modal_foot canvas_edge_overlap e2e_detail_panel local_queue turn_chips ui_budget pwa_install instance_lock autostart desktop_autostart desktop_chrome tray"

if [ $# -gt 0 ]; then SUITES="$*"; fi
for s in $SUITES; do
  case "$s" in
    harness_selfcheck|defer_render|frontend_diag|compaction_ledger|model_retry|e2e_canvas_topology|e2e_node_capability|task_debug_modal|verify_trace|chat_rebuild|quick_model|image_preview|round_detail|mermaid_preview|branch_pop|task_revert|loop_lock|compact_panel|node_modal_foot|canvas_edge_overlap|e2e_detail_panel|local_queue|turn_chips|ui_budget|pwa_install|instance_lock|autostart|desktop_autostart|desktop_chrome|tray) ;;
    *) echo "[e2e] 未知套件: $s（可选：harness_selfcheck | defer_render | frontend_diag | compaction_ledger | model_retry | quick_model）"; exit 2 ;;
  esac
done

e2e_require_bin || exit 2

echo "=============================================="
echo " e2e 全量验证"
echo " 服务可执行文件: $E2E_BIN"
echo " 套件顺序      : $SUITES"
echo "=============================================="

# ── 前置检查：目标端口必须干净。
# 若上一轮留下了孤儿服务，本轮会连到旧二进制并通过 —— 这是最危险的假阳性来源。
PORTS_USED=""
for s in $SUITES; do
  case "$s" in
    harness_selfcheck) ;;  # 不起后端进程，不占端口
    defer_render)        PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8399} ${MOWEN_FAKE_PORT:-8398}";;
    frontend_diag)       PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8397} ${MOWEN_FAKE_PORT:-8396}";;
    compaction_ledger)   PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8395} ${MOWEN_FAKE_PORT:-8394}";;
    model_retry)         PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8393} ${MOWEN_FAKE_PORT:-8392}";;
    e2e_canvas_topology) PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8387} ${MOWEN_FAKE_PORT:-8386}";;
    e2e_node_capability) PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8391} ${MOWEN_FAKE_PORT:-8390}";;
    task_debug_modal)    PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8389} ${MOWEN_FAKE_PORT:-8388}";;
    verify_trace)        PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8385} ${MOWEN_FAKE_PORT:-8384}";;
    chat_rebuild)        PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8401} ${MOWEN_FAKE_PORT:-8400}";;
    quick_model)         PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8383} ${MOWEN_FAKE_PORT:-8382}";;
    image_preview)       PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8381} ${MOWEN_FAKE_PORT:-8380}";;
    round_detail)        PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8379} ${MOWEN_FAKE_PORT:-8378}";;
    mermaid_preview)     PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8403} ${MOWEN_FAKE_PORT:-8402}";;
    branch_pop)          PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8427} ${MOWEN_FAKE_PORT:-8426}";;
    task_revert)         PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8437} ${MOWEN_FAKE_PORT:-8436}";;
    loop_lock)           PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8405} ${MOWEN_FAKE_PORT:-8404}";;
    compact_panel)       PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8407} ${MOWEN_FAKE_PORT:-8406}";;
    node_modal_foot)     PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8409} ${MOWEN_FAKE_PORT:-8408}";;
    canvas_edge_overlap) PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8411} ${MOWEN_FAKE_PORT:-8410}";;
    e2e_detail_panel)    PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8413} ${MOWEN_FAKE_PORT:-8412}";;
    local_queue)         PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8415} ${MOWEN_FAKE_PORT:-8414}";;
    turn_chips)          PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8417} ${MOWEN_FAKE_PORT:-8416}";;
    ui_budget)           PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8419} ${MOWEN_FAKE_PORT:-8418}";;
    pwa_install)         PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8471} ${MOWEN_FAKE_PORT:-8470}";;
    # 8444 是「被拒的那次想用而用不上」的口，8445 是另一个数据根的常驻口（脚本内写死）
    instance_lock)       PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8443} 8444 8445";;
    # 自启登记是纯命令行动作，不监听任何口；8446 只用来反证「没顺手把服务起起来」
    autostart)           PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8446}";;
    # 开机自启的 HTTP 面：8473 是常驻被测口，8474 是漂移段起的第二个实例（同数据根、换端口）
    desktop_autostart)   PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8473} ${MOWEN_E2E_PORT2:-8474}";;
    # 无边框窗口的把手（页内假桥 + headless Chromium）：8478 被测服务，8477 假模型
    desktop_chrome)      PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8478} ${MOWEN_FAKE_PORT:-8477}";;
    # --tray 面：8475 带图标常驻，8476 是漂移段的第二个 --tray 实例（同数据根、换端口）
    tray)                PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8475} ${MOWEN_E2E_PORT2:-8476}";;
  esac
done
DIRTY=0
for p in $PORTS_USED; do
  if e2e_port_in_use "$p"; then
    echo "[e2e][FATAL] 端口 $p 已被占用（疑似上一轮残留）"
    DIRTY=1
  fi
done
if [ "$DIRTY" -ne 0 ]; then
  echo "[e2e][FATAL] 存在脏端口，继续跑可能连到旧二进制并虚假通过。先清理："
  for p in $PORTS_USED; do
    MSYS_NO_PATHCONV=1 netstat -ano 2>/dev/null | grep ":$p .*LISTENING" | sed 's/^/[e2e][FATAL]   /'
  done
  echo "[e2e][FATAL] 清理命令： MSYS_NO_PATHCONV=1 taskkill /PID <PID> /F /T"
  exit 2
fi

T0=$(date +%s)
AGG=0
ROWS=""
for s in $SUITES; do
  ST=$(date +%s)
  bash "$HERE/run_${s}.sh"
  RC=$?
  [ "$RC" -gt "$AGG" ] && AGG="$RC"
  case "$RC" in
    0) V="PASS" ;;
    1) V="FAIL" ;;
    *) V="ERROR" ;;
  esac
  ROWS="${ROWS}| $(printf '%-20s' "$s") | $(printf '%-6s' "$V") | $(( $(e2e_now) - ST ))s |\n"
done

echo ""
echo "=============================================="
echo " 汇总"
echo "=============================================="
printf '| %-20s | %-6s | %s |\n' "套件" "结果" "耗时"
printf '|%s|%s|%s|\n' "$(printf '%.0s-' {1..22})" "$(printf '%.0s-' {1..8})" "$(printf '%.0s-' {1..8})"
printf '%b' "$ROWS"
printf '| %-20s | %-6s | %ss |\n' "总计" "$([ "$AGG" -eq 0 ] && echo PASS || echo FAIL)" "$(( $(e2e_now) - T0 ))"
echo ""
echo "[e2e] 退出码 = $AGG   (0=全通过 · 1=断言失败 · 2=环境异常或孤儿残留)"
exit $AGG
