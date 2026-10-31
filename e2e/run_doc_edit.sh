#!/usr/bin/env bash
# 套件：Word 预览（.doc / .docx 两种格式）+ 版式格的导航外框（大纲/页码/字数/缩放）+ 编辑工具栏
#
#   0) .docx：版式页签显形、纸面有页、工具栏渲染齐全、左栏大纲按 data-outline 建出条目
#   1) 点段落 → 编辑范围提示落在 p:2；点「加粗」→ 段落重排后真的变粗（文件已改，不是乐观更新）
#   2) 「撤销」可用 → 点了回退，段落回到不加粗（字节快照放回去）；「重做」再放回来
#   2c) ribbon 的新旋钮：段落样式 / 大纲级别 / 字号升降（按字号码表跳档）/ 左缩进增减（em）
#   2d) 查找：命中数、当前条滚进视口、回车与 Shift+回车双向环绕、Esc 撤掉描痕且不动文件
#   2e) 页边距角标：每一张纸的 ::before 四条边＝这一节自己的四条 padding
#   3) 大纲：条目数/层级/缩进对齐；点一条纸面滚到那一段且该条高亮
#   4) 状态栏：页码与纸面页数一致、字数非零；缩放 ±一档只改显示不改页数
#   5) .doc：走 Markdown 预览，**不画版式页签**（wordproc 只排 OOXML，.doc 读不出字号与页边距）
#   6) 行网格 × 倍数行距（第二份夹具 doc_grid_fixture.docx，五段各走一条分支）
#   7) console.error = 0、pageerror = 0
#
# 夹具两条路，各自都有理由：
#   · .docx 由 e2e/lib/make_docx.js 现造（零依赖打包最小 OOXML）——断言要的是「第 2 段是普通
#     正文且没加粗」这个**已知起点**，拿现成文件去猜它现在粗不粗，判据就悬在别人的文件上了。
#   · .doc 没法现造（Word 97 复合文档，piece 表不是拼几段文本就成的），所以用一份真机 .doc
#     做只读夹具（e2e/fixtures/legacy.doc）。
#
# 用法：bash e2e/run_doc_edit.sh
set -uo pipefail
_e2e_src="${BASH_SOURCE[0]}"
[ "$_e2e_src" = "${_e2e_src%/*}" ] && _e2e_src="./$_e2e_src"
source "$(cd "${_e2e_src%/*}" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8367}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8366}"
DATA_DIR="$E2E_RUNDIR/.mowen-docedit"

e2e_init "doc_edit" || exit 2
e2e_require_bin || exit 2

rm -rf "$DATA_DIR"
mkdir -p "$DATA_DIR/.mowen"

e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_docedit.log" || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_docedit.log" || exit 2
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-docedit")" || exit 2

# worker 工作目录的唯一出处：后端 /workspace 的 dir 字段（前端一律不准自己拼 workingDir）。
WSDIR="$(curl -s -m 10 --noproxy '*' "http://127.0.0.1:$E2E_PORT/api/ai/workers/$WID/workspace" \
  | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.dir)}catch(e){console.log('')}})")"
if [ -z "$WSDIR" ]; then
  echo "[e2e] 取不到 worker 工作目录"
  e2e_cleanup
  exit 2
fi
echo "[e2e] worker 工作目录 = $WSDIR"

# 夹具落进工作目录（两条路各一份：现造的 .docx + 真机只读的 .doc）。
# 一律走 node 的 fs/path 而不拼字符串：WSDIR 是 Windows 风格路径，在 Git Bash 里手工换分隔符
# 容易换漏，而换漏的后果是夹具落到别处、套件对着空目录断言（假阴性，比报错更难查）。
#
# 夹具的形状是按断言定的，改段序前先读 verify_doc_edit.js 顶部那几条：
#   p:2 必须是**没写大纲层级的普通正文**（加粗/撤销/重做三条都点在它身上）；
#   前四条给大纲栏，且四条里两路来源都要有——直接写 w:outlineLvl 的两条，
#   层级住在 styles.xml 里的两条（中文 Word 存出来的就是这个形状）；
#   中间填几十段正文把它撑到多页，否则「点大纲滚过去」这条断言在没有滚动空间的单页上永远过。
"$E2E_NODE_BIN" -e "
const fs = require('fs'), path = require('path');
const { makeDocx } = require(process.argv[1]);
const P = [];
P.push({ text: '长客数据库展示系统操作说明', level: 0 });   // 直接写层级
P.push({ text: '一、系统登录', style: '1' });              // 层级写在 styles.xml 里（heading 1）
P.push({ text: '第一段正文，用来点加粗。' });               // ← p:2：不许带层级
for (let i = 1; i <= 26; i++) P.push('正文段落 ' + i + '：用来把这一节撑到下一页。');
P.push({ text: '1.1 车辆详情查询', style: '2' });           // styles.xml 的 heading 2
P.push({ text: '第二段正文，用来验撤销与重做。' });
for (let i = 1; i <= 30; i++) P.push('正文段落 B' + i + '：继续把文档撑长。');
P.push({ text: '1.1.1 加车型配置', level: 2 });             // 直接写三层
// 尾段要够多：点大纲那条断言要求「目标段能真滚到滚动口」，而滚动的上限是
// 「文档总高 − 视口高」。尾巴太短的话目标段根本顶不到口上，断言就只能放宽成
// 「大致滚到了附近」——那种断言在「点一下滚半路」的坏实现上照样绿。
for (let i = 1; i <= 40; i++) P.push('尾段 ' + i + '。');
fs.writeFileSync(path.join(process.argv[2], 'doc_edit_fixture.docx'), makeDocx(P, { styles: true }));
// 第二份夹具只管一件事：行网格 × 行距倍数。五段各走一条分支，段号就是断言里的 p:N。
// 间距取 312 twips（15.6pt）——真实那份中文模板写的就是这个数。
const G = [
  { text: '甲：1.5 倍行距，开了网格。', line: 360 },
  { text: '乙：固定 21 磅，开了网格也不吸。', line: 420, lineRule: 'exact' },
  { text: '丙：没写行距，吸成一格。' },
  { text: '丁：1.5 倍但明说不吸网格。', line: 360, nosnap: true },
  // 戊：同一行里两枚字号（二号 22pt + 五号 10.5pt），Range 量出的行盒因此一颗高一颗矮。
  // 吸线那步的量尺在「各行不齐」时必须放弃——没有这一条，「统一按第一行吸」的实现照样全绿。
  { line: 360, runs: [
    { text: '戊：混字号', sz: 44 },
    { text: '——各行行盒不齐，该跳过吸线。', sz: 21 },
  ] },
];
fs.writeFileSync(path.join(process.argv[2], 'doc_grid_fixture.docx'), makeDocx(G, { grid: 312 }));
fs.copyFileSync(path.join(process.argv[3], 'legacy.doc'), path.join(process.argv[2], 'legacy.doc'));
console.log('[fixture] docx + doc 已落进 ' + process.argv[2] + '（' + P.length + ' 段）');
" "$E2E_HERE/lib/make_docx.js" "$WSDIR" "$E2E_HERE/fixtures" || { e2e_cleanup; exit 2; }

MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
  NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_doc_edit.js" "$WID"
RC=$?

e2e_cleanup
e2e_assert_port_free "$E2E_PORT" || exit 2
e2e_assert_port_free "$E2E_FPORT" || exit 2
exit "$RC"
