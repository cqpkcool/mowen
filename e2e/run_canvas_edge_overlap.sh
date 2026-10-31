#!/usr/bin/env bash
# 一键验证：画布卡片压在「与它无关」的连线上时会告警，拖开就恢复。
#
# 守护的硬指标（详见 verify_canvas_edge_overlap.js 头部注释）：
#   1) 出厂画布（后端拓扑布局结果）的压线集合与「已登记基线」严格相等 —— 基线现为空：
#      卡片收成 96×80、行距放宽到 88 后，回喂边两端落到不同行，出厂画布自己不再穿模
#      （历史结论与逐次登记的缘由都写在 .js 里那段 KNOWN_BASELINE 注释）
#   2) 真鼠标把一张卡片拖到某条无关连线的中点 ⇒ 卡片描边 .rf-onedge，
#      data-onedge 与该卡片自己渲染出的「节点名·任务说明 → 节点名·任务说明」逐字一致，
#      侧栏同时出现「⚠ 压在连线 …」
#   3) 三幅快照（基线/拖后/拖回）里没有任何卡片为「自己参与的边」告警；
#      且新增告警只准点名与被拖卡片相连的那几条边（拖一张卡片只会挪它自己的线）
#   4) 关窗重开（重新 GET + 整幅重画）后结论不变；拖回原位后回到基线，且坐标确实落库
#   5) 兜底：无 pageerror/console.error，节点数与连线数不变
#
# 变异验证（两轮均红）：注掉 renderEdges 里的 markEdgeOverlaps(geo) → 8 项红；
#                    废掉端点排除 → 4 项红。另配 Go 侧静态围栏 TestStaticEdgeOverlapDetectionWired。
#                    （那两轮的计数是卡片还宽的时候量的。）
# 2026-10-05 卡片收成 96×80 后新增的「── 0 几何契约」两格另打三刀，台账在仓库外
# scratch/canvasmut/run_e2e.py：出端口算式往回缩 6px / .rf-cnode 改 box-sizing:content-box /
# 箭头尖退让 2→9px ⇒ 三刀各只红那一格（静态围栏看不见算式与实际画出的矩形）；
# 对照：只改描边颜色 → 全绿。3 抓 + 1 对照，0 失手。
#
# 用法：bash e2e/run_canvas_edge_overlap.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8411）
#   MOWEN_FAKE_PORT  假模型端口（默认 8410）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件，
#    否则测的是旧页面（假通过）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8411}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8410}"
DATA_DIR="$E2E_RUNDIR/.mowen-canvas-edge-overlap"

e2e_init "canvas_edge_overlap" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：本套件不跑任何节点，起它只为与其它画布套件同一套端口隔离口径
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_canvas_overlap.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_canvas_overlap.log" || exit 2

# ── 3. 建 worker（拿到出厂默认画布：压线判定的首要断言就是这套布局必须干净）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-edgeoverlap")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_canvas_edge_overlap.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "canvas_edge_overlap" "$RC" "$T0"
exit $RC
