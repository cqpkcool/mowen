#!/usr/bin/env bash
# 套件：办公窗（docx / xlsx / pptx 三形的整窗预览，2026-11-01 起重做的那一页）
#
#   真产品路径：三份夹具落进 worker 工作目录 → 前端双击 → openFile 按 officeKindByName 分派
#   → OfficeView.open → GET /api/ai/workers/:id/files/doc-layout 拿后端排好的那棵树
#   → 写侧 POST /files/doc-format（三条互斥通道：docx 走 wordproc 那三族，
#     xlsx 的一格样式走 sheetproc、pptx 的一段样式走 slideproc，
#     而"只改文字"那两形仍各走 docproc 的 CapPatch——公式栏那一格与'改这段文字'那一枚）
#   → 每次改完重新读一遍版式，在真 Chromium 里量。
#
# 这一本为什么必须存在（而不是靠 Go 侧那四本静态围栏）：
#   围栏钉得住"接线与形状"（页签名单、控件发的字段名在后端那张表里查得到、分派表没写错页名），
#   钉不住这三类只有浏览器才现得了形的东西：
#     · 分派真的换了宿主——双击 docx 之后画出来的是 #ofPaper 而不是 #fmFormatPaper；
#     · 一次改动的闭环——按下去之后文件里的字节确实变了，且回显读得回来（要真发 HTTP、真重排）；
#     · 可见性与层叠——放映那一层按 Esc 只收自己，不带走整张办公窗（hidden 被作者侧 display 顶掉那一族）。
#   2026-11-03 那条裁定落地之后，这一本还多背一条：老预览那一路对三形**一个字都不剩**——
#   正文那一路的名单已收窄成 /\.doc$/，三形只能进办公窗，所以 A 组里既有"进得来"也有"回不去"。
#
# 夹具：e2e/lib/office_fixtures.js（docx 的段落与期望字数只写一次）
#       + e2e/lib/make_xlsx.js 的 GRID_FIXTURE（三张表，含一张 hidden）
#       + e2e/lib/office_fixtures.js 的 OL_FIXTURE（outline_group.xlsx：两张表，一张汇总在明细下方、
#         一张 sheetPr/outlinePr@summaryBelow="0"，外带一组文件里就整组藏着的明细——V 组那 11 条判据的起点）
#       + e2e/lib/make_pptx.js 的 DECK_FIXTURE（两张，第二张 p:sldId@show="0"）。
#
# 用法：bash e2e/run_office_view.sh
# 环境变量：MOWEN_E2E_PORT(8641) MOWEN_FAKE_PORT(8640) MOWEN_E2E_BIN(../server.exe)
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 之后必须先重新构建再跑，
#    否则跑的是旧包——新判据会恒红（这条坑记在 lib/harness.sh 顶部）。
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8641}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8640}"
DATA_DIR="$E2E_RUNDIR/.mowen-officeview"

e2e_init "office_view" || exit 2
e2e_require_bin || exit 2

rm -rf "$DATA_DIR"
mkdir -p "$DATA_DIR/.mowen"

e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_officeview.log" || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_officeview.log" || exit 2
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-officeview")" || exit 2

# worker 工作目录的唯一出处：后端 /workspace 的 dir 字段。
WSDIR="$(curl -s -m 10 --noproxy '*' "http://127.0.0.1:$E2E_PORT/api/ai/workers/$WID/workspace" \
  | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.dir)}catch(e){console.log('')}})")"
if [ -z "$WSDIR" ]; then
  echo "[e2e] 取不到 worker 工作目录"
  e2e_cleanup
  exit 2
fi
echo "[e2e] worker 工作目录 = $WSDIR"

# 三份夹具落进工作目录（走 node 的 fs/path，不拼字符串：WSDIR 是 Windows 风格路径）。
"$E2E_NODE_BIN" -e "
const path = require('path');
const fx = require(path.join(process.argv[1], 'office_fixtures.js'));
const made = fx.writeAll(process.argv[2]);
console.log('[fixture] ' + made.join(' / ') + ' 已落进 ' + process.argv[2]);
" "$E2E_HERE/lib" "$WSDIR" || { e2e_cleanup; exit 2; }

MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
  NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_office_view.js" "$WID"
RC=$?

e2e_cleanup
e2e_assert_port_free "$E2E_PORT" || exit 2
e2e_assert_port_free "$E2E_FPORT" || exit 2
exit "$RC"
