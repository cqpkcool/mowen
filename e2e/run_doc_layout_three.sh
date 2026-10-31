#!/usr/bin/env bash
# 套件：版式那一格换读者之后的三条新路——.xlsx 走 sheetproc、.pptx 走 slideproc、
# 旧二进制 .xls 走 sheetproc 里自造的那一路 BIFF8（真产品路径：HTTP + 前端渲染器）
#
#   1) .xlsx：版式页签显形 → 三张表全画上纸 → 名单/状态栏/警告条按后端清单说话
#             → 列宽与行高**在浏览器里量**（Excel 那条 px = round(N×mdw+5) 与「声明的行高不许被撑高」）
#   2) .pptx：画布尺寸＝sldSz → 每枚形状按文件里的 EMU 落在 absolute 的位置上 → 没有版面框的那枚不出现但点名
#   3) .xls ：版式页签显形（旧二进制里唯一有读者的一形）→ 网格画上纸 → 四格都画成文件里那个数本身
#             → 档 B 那两句「几格是数式、几格是日期格式」在提示条里点名（数式/日期的换算在这条路上没有，
#               页面上不许替文件编一串折出来的字）
#   4) 三族共用那一层壳的三条：警告条在纸面外、缩放层包住纸面、Word 的工具栏在这几种文件上摘掉
#
# 文件名还叫 three 是注册表的键名（e2e/run_all.sh 的 SUITES 与 PORTS 那张表都按它点名），
# 不为「四形」改键名——改名的代价是那一整排引用，而套件本来就按「版式这一格」而不是按形状数分工。
#
# 为什么这一套要单独开、不并进 run_doc_edit.sh：
#   那边整条链的判据是「改了文件纸面跟着变」（加粗/撤销/字号升降），要发写请求；
#   这一格对 xlsx/pptx **只画不改**，两条路的夹具、断言与失败原因都不同源。
#   混在一起的症状是「.docx 的编辑红了」与「xlsx 根本画不出来」挤在同一份报告里，读不出哪族塌了。
#
# 为什么这些数要在浏览器里量（Go 侧已经判过一遍了）：
#   sheetproc 的列宽落的是 calc(Nch + Mpx)，ch 由谁量出来、行高会不会被继承的行距撑开，
#   都只在浏览器里成立；slideproc 的 absolute 落点也一样。Go 单测只有字节，没有布局。
#   本机实测过的两条（表宽缺省时 fixed 不生效、继承的行距把 30 磅的吸成 26.47 磅）都是这一层才红的。
#
# 夹具：e2e/lib/make_xlsx.js 与 make_pptx.js 现造（与 make_docx.js 同一个打包件 zip.js）；
#       .xls 造不出来，用的是 e2e/fixtures/layout_legacy.xls 那份在册字节（sha1 在下面现算现比）。
#       断言的期望值从**同一份 spec** 算出来，不在脚本里复述数字——复述就是第二把尺子。
#
# 用法：bash e2e/run_doc_layout_three.sh
# 环境变量：MOWEN_E2E_PORT(8373) MOWEN_FAKE_PORT(8372) MOWEN_E2E_BIN(../server.exe)
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 之后必须先重新构建再跑，
#    否则跑的是旧包——新判据会恒红（这条坑记在 lib/harness.sh 顶部）。
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8373}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8372}"
DATA_DIR="$E2E_RUNDIR/.mowen-layout3"

e2e_init "doc_layout_three" || exit 2
e2e_require_bin || exit 2

rm -rf "$DATA_DIR"
mkdir -p "$DATA_DIR/.mowen"

e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_layout3.log" || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_layout3.log" || exit 2
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-layout3")" || exit 2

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
# .xls 那一枚是**在册的字节**：旧二进制没法在浏览器侧现造（zip.js 只够 OOXML 那两种），
# 与 run_doc_edit.sh 里那份 legacy.doc 同一条路。它由 sheetproc 的 synth（Go 写的那一路 BIFF8）造出来，
# 仓库外的 xlsoracle 那本账已按 xlrd 判过 MATCH。
# sha1 在这儿现算现比：verify_* 里那几个期望数（四格都写 1234.5、两句各报 2 与 1）是从这枚字节的
# BIFF 记录数出来的——字节换了就该先红在这一句，而不是红成「后端读错了」。
"$E2E_NODE_BIN" -e "
const fs = require('fs'), path = require('path'), crypto = require('crypto');
const x = require(path.join(process.argv[1], 'make_xlsx.js'));
const p = require(path.join(process.argv[1], 'make_pptx.js'));
const dir = process.argv[2], fix = process.argv[3];
const legacy = 'layout_legacy.xls';
const WANT_SHA = 'aad11005286e0d36047ed2b6edf7f1ca6c01f23a';
const got = crypto.createHash('sha1').update(fs.readFileSync(path.join(fix, legacy))).digest('hex');
if (got !== WANT_SHA) {
  console.error('[fixture] ' + legacy + ' 的字节对不上：期望 ' + WANT_SHA + ' 实得 ' + got);
  process.exit(2);
}
fs.writeFileSync(path.join(dir, x.E2E_FILE_NAME), x.makeXlsx(x.GRID_FIXTURE));
fs.writeFileSync(path.join(dir, p.E2E_FILE_NAME), p.makePptx(p.DECK_FIXTURE));
fs.copyFileSync(path.join(fix, legacy), path.join(dir, legacy));
console.log('[fixture] ' + x.E2E_FILE_NAME + ' + ' + p.E2E_FILE_NAME + ' + ' + legacy + ' 已落进 ' + dir);
" "$E2E_HERE/lib" "$WSDIR" "$E2E_HERE/fixtures" || { e2e_cleanup; exit 2; }

MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
  NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_doc_layout_three.js" "$WID"
RC=$?

e2e_cleanup
e2e_assert_port_free "$E2E_PORT" || exit 2
e2e_assert_port_free "$E2E_FPORT" || exit 2
exit "$RC"
