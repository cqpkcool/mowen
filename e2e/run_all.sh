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
SUITES="harness_selfcheck defer_render frontend_diag compaction_ledger model_retry e2e_canvas_topology e2e_node_capability task_debug_modal verify_trace chat_rebuild quick_model image_preview round_detail mermaid_preview md_code_tools loop_lock compact_panel node_modal_foot canvas_edge_overlap edge_iface e2e_detail_panel local_queue turn_chips ui_budget canvas_flow ctx_usage_panel ctx_msgs user_memory role_preset_maint maint_tables cap_ocr_preview devenv_paths path_pickers branch_pop task_revert pwa_install instance_lock autostart desktop_autostart desktop_chrome tray render_parity idle_breath scheduled_tasks workflow file_tree file_tree_refresh doc_edit doc_layout_three doc_landing pdf_scroll history_paging resume_tpl resume_tpl_upload resume_tpl_kinds attachment_pdf"

if [ $# -gt 0 ]; then SUITES="$*"; fi
for s in $SUITES; do
  case "$s" in
    harness_selfcheck|defer_render|frontend_diag|compaction_ledger|model_retry|e2e_canvas_topology|e2e_node_capability|task_debug_modal|verify_trace|chat_rebuild|quick_model|image_preview|round_detail|mermaid_preview|md_code_tools|loop_lock|compact_panel|node_modal_foot|canvas_edge_overlap|edge_iface|e2e_detail_panel|local_queue|turn_chips|ui_budget|canvas_flow|ctx_usage_panel|ctx_msgs|user_memory|role_preset_maint|maint_tables|cap_ocr_preview|devenv_paths|path_pickers|branch_pop|task_revert|pwa_install|instance_lock|autostart|desktop_autostart|desktop_chrome|tray|render_parity|idle_breath|scheduled_tasks|workflow|file_tree|file_tree_refresh|doc_edit|doc_layout_three|doc_landing|pdf_scroll|history_paging|resume_tpl|resume_tpl_upload|resume_tpl_kinds|attachment_pdf) ;;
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
    # 工作流面板（无任值守画布，同构定时任务）：8359 被测服务，8358 假模型
    workflow)            PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8359} ${MOWEN_FAKE_PORT:-8358}";;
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
    md_code_tools)       PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8442} ${MOWEN_FAKE_PORT:-8441}";;
    loop_lock)           PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8405} ${MOWEN_FAKE_PORT:-8404}";;
    compact_panel)       PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8407} ${MOWEN_FAKE_PORT:-8406}";;
    node_modal_foot)     PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8409} ${MOWEN_FAKE_PORT:-8408}";;
    canvas_edge_overlap) PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8411} ${MOWEN_FAKE_PORT:-8410}";;
    # 接口兼容判据（拖线拦截 + 接口页签 + 灰态名单 + 存量诊断）：8631 被测服务，8630 假模型
    edge_iface)          PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8631} ${MOWEN_FAKE_PORT:-8630}";;
    e2e_detail_panel)    PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8413} ${MOWEN_FAKE_PORT:-8412}";;
    local_queue)         PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8415} ${MOWEN_FAKE_PORT:-8414}";;
    turn_chips)          PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8417} ${MOWEN_FAKE_PORT:-8416}";;
    ui_budget)           PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8419} ${MOWEN_FAKE_PORT:-8418}";;
    canvas_flow)         PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8421} ${MOWEN_FAKE_PORT:-8420}";;
    ctx_usage_panel)     PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8423} ${MOWEN_FAKE_PORT:-8422}";;
    ctx_msgs)           PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8617} ${MOWEN_FAKE_PORT:-8616}";;
    # 用户记忆是否进了真发出去的请求：8481 被测服务，8480 记录消息逐条内容的假模型
    user_memory)         PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8481} ${MOWEN_FAKE_PORT:-8480}";;
    role_preset_maint)   PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8425} ${MOWEN_FAKE_PORT:-8424}";;
    branch_pop)          PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8427} ${MOWEN_FAKE_PORT:-8426}";;
    task_revert)         PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8437} ${MOWEN_FAKE_PORT:-8436}";;
    maint_tables)        PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8469} ${MOWEN_FAKE_PORT:-8468}";;
    # 结果里框 OCR 文字区域：8482 被测服务，8483 建 worker 用的假模型（本轮不调它，只调本地 OCR）
    cap_ocr_preview)     PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8482} ${MOWEN_FAKE_PORT:-8483}";;
    devenv_paths)        PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8611} ${MOWEN_FAKE_PORT:-8610}";;
    path_pickers)        PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8627} ${MOWEN_FAKE_PORT:-8626}";;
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
    # 「实时流 = 刷新流」终态同构（docs/render-stream-consistency.md §7）
    render_parity)       PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8431} ${MOWEN_FAKE_PORT:-8430}";;
    # 刷新只取一页 + 上翻页 + DONE 只替换窗口（8484/8485 与 doc_layout_three 之后那批错开）
    history_paging)      PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8485} ${MOWEN_FAKE_PORT:-8484}";;
    # 硬杀服务再重启：残留呼吸节点必须被熄灭（同文档 D9；脚本按端口挑 PID，只杀自己这两口）
    idle_breath)         PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8453} ${MOWEN_FAKE_PORT:-8452}";;
    # 定时任务面板（微信自动回复）启停 + 全局配置落盘：8369 被测服务，8368 假模型
    scheduled_tasks)     PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8369} ${MOWEN_FAKE_PORT:-8368}";;
    # dock「文件」面板那一列的 IDEA 形状 + 右键菜单（只量列表那一层，一轮模型都不打 ⇒ 只占一口）
    file_tree)           PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8460}";;
    # 工具写完文件后那一列树自己追平（真进程 + 真流式 tool_calls）：8463 被测服务，8462 假模型
    file_tree_refresh)   PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8463} ${MOWEN_FAKE_PORT:-8462}";;
    # Word 预览（.doc/.docx 两种格式）+ 版式编辑工具栏：8367 被测服务，8366 假模型
    doc_edit)            PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8367} ${MOWEN_FAKE_PORT:-8366}";;
    # xlsx 网格 + pptx 幻灯片两条新版式路（同一格换读者）：8373 被测服务，8372 假模型
    doc_layout_three)    PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8373} ${MOWEN_FAKE_PORT:-8372}";;
    # 文档预览的落地页（roe-office 白底页：先落地、点卡片才进正文）：8375 被测服务，8374 假模型
    doc_landing)         PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8375} ${MOWEN_FAKE_PORT:-8374}";;
    # 版式那格的 PDF 读者（连续滚动 + 懒画 + 文字层与查找）：8621 被测服务，8620 假模型
    pdf_scroll)          PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8621} ${MOWEN_FAKE_PORT:-8620}";;
    # 简历模板助手整链验收（成稿→约束生成→渲染并导出，JSON/HTML/pdf/docx/pptx 真落盘）：8449 被测服务，8448 假模型
    resume_tpl)          PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8449} ${MOWEN_FAKE_PORT:-8448}";;
    resume_tpl_upload)   PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8451} ${MOWEN_FAKE_PORT:-8450}";;
    resume_tpl_kinds)    PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8453} ${MOWEN_FAKE_PORT:-8452}";;
    # 大文档那条路（骨架化 + 槽位档：模型只交映射、模板本地合成）：8461 被测服务，8460 假模型
    # 附件 PDF 内联整链（上传即抽正文内联 → tasks 落库 → 折进请求体 → 假模型收到的请求体里有正文）：8625 被测服务，8624 假模型
    attachment_pdf)      PORTS_USED="$PORTS_USED ${MOWEN_E2E_PORT:-8625} ${MOWEN_FAKE_PORT:-8624}";;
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
