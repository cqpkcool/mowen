#!/usr/bin/env bash
# 套件：文档预览的「落地页」（roe-office 那张白底启动页）
#
# 用户裁定（2026-10-31）：点开 docx / xlsx（含新版 Excel 的另外四形）/ pptx 时，预览那一格先落在
# 一张白底页上（标题 roe-office、一条「打开文件...」卡片、下面一行「最近文件」），点卡片才进正文。
# 样板是仓库外 agent/doc/roe-desktop 的 crates/slint-shell/ui/app.slint:5842 那一节。
#
# 本套件只验**入口顺序与第一屏的样子**，不重验正文内容（那是 doc_edit / doc_layout_three 的活）：
#   1) docx：打开后先见白底页——标题/卡片/「最近文件」都在，「暂无最近文件」是空态；
#      尺寸与色值在浏览器里量（24px/700 标题、64px 卡片、#f7f7fa 底、#e5e7eb 描边、6px 圆角、
#      13px/600 的标签、白底铺满整格——只钉「有规则」的话，下一次有人把卡片压成 48px 也不会响）；
#      **点开这一下不许发 files/doc**：白底页是入口，不是「后台先抓一遍正文再盖住」。
#   2) 点「打开文件...」→ 正文出现、白底页消失、宿主类被摘掉；「最近文件」写入本机（按 worker 分开）。
#   3) 再打开同一份：白底页上有一条最近文件；点它**直接进正文**（不再盖一层白底页）——
#      这就是 openFile 的 enter 那一参唯一会被踩到的路。
#   4) xlsx / pptx 同形（门借 08e 那张渲染器表，不另写清单）。
#   5) 反面两条：旧版 .xls 与旧版 .doc **不在这张页上**。.xls 正文那一格只有 files/doc 的
#      「不支持」，送上去等于把人直接送进那句错误；.doc 只有正文读者、没有版式读者，
#      它走的是原来那条 Markdown 预览。
#
# 夹具全部现造（docx/xlsx/pptx 走 e2e/lib 里那三个打包件），.xls 与 .doc 用 e2e/fixtures 在册字节
# （旧二进制浏览器侧造不出来）。这一套不断言文件内容，所以不需要从 spec 算期望值。
#
# 用法：bash e2e/run_doc_landing.sh
# 环境变量：MOWEN_E2E_PORT(8375) MOWEN_FAKE_PORT(8374) MOWEN_E2E_BIN(../server.exe)
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 之后必须先重新构建再跑，
#    否则跑的是旧包——这一套的每一条都会恒红（这条坑记在 lib/harness.sh 顶部）。
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8375}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8374}"
DATA_DIR="$E2E_RUNDIR/.mowen-doclanding"

e2e_init "doc_landing" || exit 2
e2e_require_bin || exit 2

rm -rf "$DATA_DIR"
mkdir -p "$DATA_DIR/.mowen"

e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_landing.log" || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_landing.log" || exit 2
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-landing")" || exit 2

# worker 工作目录的唯一出处：后端 /workspace 的 dir 字段。
WSDIR="$(curl -s -m 10 --noproxy '*' "http://127.0.0.1:$E2E_PORT/api/ai/workers/$WID/workspace" \
  | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.dir)}catch(e){console.log('')}})")"
if [ -z "$WSDIR" ]; then
  echo "[e2e] 取不到 worker 工作目录"
  e2e_cleanup
  exit 2
fi
echo "[e2e] worker 工作目录 = $WSDIR"

# 五份夹具落进工作目录。文件名与 verify_doc_landing.js 顶部那几个常量同名——
# 改名前先读那边的注释：xlsx/pptx 的单元数不属于本套件的判据，这里只借它们「有读者」这件事。
"$E2E_NODE_BIN" -e "
const fs = require('fs'), path = require('path');
const { makeDocx } = require(path.join(process.argv[1], 'make_docx.js'));
const x = require(path.join(process.argv[1], 'make_xlsx.js'));
const p = require(path.join(process.argv[1], 'make_pptx.js'));
const dir = process.argv[2], fix = process.argv[3];
fs.writeFileSync(path.join(dir, 'landing_doc.docx'), makeDocx([
  { text: '落地页夹具', level: 0 },
  '第一段正文：用来确认点开卡片之后真的进了正文预览。',
]));
fs.writeFileSync(path.join(dir, 'landing_grid.xlsx'), x.makeXlsx(x.GRID_FIXTURE));
fs.writeFileSync(path.join(dir, 'landing_deck.pptx'), p.makePptx(p.DECK_FIXTURE));
fs.copyFileSync(path.join(fix, 'layout_legacy.xls'), path.join(dir, 'layout_legacy.xls'));
fs.copyFileSync(path.join(fix, 'legacy.doc'), path.join(dir, 'legacy.doc'));
console.log('[fixture] docx + xlsx + pptx + xls + doc 已落进 ' + dir);
" "$E2E_HERE/lib" "$WSDIR" "$E2E_HERE/fixtures" || { e2e_cleanup; exit 2; }

MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
  NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_doc_landing.js" "$WID"
RC=$?

e2e_cleanup
e2e_assert_port_free "$E2E_PORT" || exit 2
e2e_assert_port_free "$E2E_FPORT" || exit 2
exit "$RC"
