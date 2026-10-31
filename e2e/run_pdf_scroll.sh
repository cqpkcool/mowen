#!/usr/bin/env bash
# 套件：版式那格的 PDF 读者（2026-10-15 整批改形：连续滚动 + 缩略图 + 文字层与页内查找）
#
#   真产品路径：.pdf 落进 worker 工作目录 → 前端双击 → openDocument 直接开到「版式」那一格
#   → GET /api/ai/workers/:id/files/pdf 拿**原样字节** → 浏览器侧 PDF.js 出占位/像素/文字层 → 真 Chromium 里量。
#
# 为什么这一套要单独开、不并进 run_doc_layout_three.sh：
#   那一条验的是「后端三个读者各自把文件排成一棵 HTML 递出来」，判据全在 Go 产出的形状上；
#   PDF 这一路的像素与文字层是**浏览器出的**，后端只递字节。两条路的失败原因不同源
#   （那边红＝读侧算错，这边红＝画侧没画），混在一起一份报告读不出哪半塌了。
#
# 为什么必须跑真浏览器（Go 侧一条判据都替代不了它）：
#   旧那三件事——纸上只有一枚 canvas（能滚 253px）、一枚文字层都没建（全选 0 字）、
#   「版式」页签对 .pdf 藏着——没有一件能在单测里看见：它们要布局、要 PDF.js、要 IntersectionObserver。
#
# 夹具：e2e/lib/make_pdf.js 现造一份七页的真字节 PDF（六竖一横、两处词频已知）。
#       断言的期望值从**同一份 spec** 算（页数、比例、字数、命中数），脚本里不复述数字。
#
# 用法：bash e2e/run_pdf_scroll.sh
# 环境变量：MOWEN_E2E_PORT(8621) MOWEN_FAKE_PORT(8620) MOWEN_E2E_BIN(../server.exe)
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 之后必须先重新构建再跑，
#    否则跑的是旧包——新判据会恒红（这条坑记在 lib/harness.sh 顶部）。
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8621}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8620}"
DATA_DIR="$E2E_RUNDIR/.mowen-pdfscroll"

e2e_init "pdf_scroll" || exit 2
e2e_require_bin || exit 2

rm -rf "$DATA_DIR"
mkdir -p "$DATA_DIR/.mowen"

e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_pdfscroll.log" || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_pdfscroll.log" || exit 2
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-pdfscroll")" || exit 2

# worker 工作目录的唯一出处：后端 /workspace 的 dir 字段。
WSDIR="$(curl -s -m 10 --noproxy '*' "http://127.0.0.1:$E2E_PORT/api/ai/workers/$WID/workspace" \
  | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.dir)}catch(e){console.log('')}})")"
if [ -z "$WSDIR" ]; then
  echo "[e2e] 取不到 worker 工作目录"
  e2e_cleanup
  exit 2
fi
echo "[e2e] worker 工作目录 = $WSDIR"

# 夹具落进工作目录（走 node 的 fs/path，不拼字符串：WSDIR 是 Windows 风格路径）。
"$E2E_NODE_BIN" -e "
const fs = require('fs'), path = require('path');
const p = require(path.join(process.argv[1], 'make_pdf.js'));
const dir = process.argv[2];
const buf = p.makePdf(p.PDF_FIXTURE);
fs.writeFileSync(path.join(dir, p.E2E_FILE_NAME), buf);
console.log('[fixture] ' + p.E2E_FILE_NAME + ' ' + buf.length + ' 字节 / ' + p.PDF_FIXTURE.pages.length + ' 页已落进 ' + dir);
" "$E2E_HERE/lib" "$WSDIR" || { e2e_cleanup; exit 2; }

MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
  NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_pdf_scroll.js" "$WID"
RC=$?

e2e_cleanup
e2e_assert_port_free "$E2E_PORT" || exit 2
e2e_assert_port_free "$E2E_FPORT" || exit 2
exit "$RC"
