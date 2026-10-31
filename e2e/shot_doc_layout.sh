#!/usr/bin/env bash
# 给 Word 版式预览那一格拍真浏览器截图（100% 与 125% 各一张），落到 tmp/。
# 夹具与 run_doc_edit.sh 同一份（同样现造 .docx，同样要求排到多页）——
# 观感验收与断言验收看的是同一张纸，不然「断言绿了但图上不对」就有了解释成本。
#
# 用法：bash e2e/shot_doc_layout.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8371）
#   MOWEN_FAKE_PORT  假模型端口（默认 8370）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   MOWEN_SHOT_DIR   截图输出目录（默认 <repo>/tmp）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 后必须先重新构建再跑。
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8371}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8370}"
DATA_DIR="$E2E_RUNDIR/.mowen-docshot"

e2e_init "doc_layout_shot" || exit 2
e2e_require_bin || exit 2

rm -rf "$DATA_DIR"
mkdir -p "$DATA_DIR/.mowen"

e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_docshot.log" || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_docshot.log" || exit 2
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-docshot")" || exit 2

WSDIR="$(curl -s -m 10 --noproxy '*' "http://127.0.0.1:$E2E_PORT/api/ai/workers/$WID/workspace" \
  | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.dir)}catch(e){console.log('')}})")"
if [ -z "$WSDIR" ]; then
  echo "[shot] 取不到 worker 工作目录"
  e2e_cleanup
  exit 2
fi

"$E2E_NODE_BIN" -e "
const fs = require('fs'), path = require('path');
const { makeDocx } = require(process.argv[1]);
const P = [];
P.push({ text: '长客数据库展示系统操作说明', level: 0 });
P.push({ text: '一、系统登录', style: '1' });
P.push({ text: '第一段正文，用来点加粗。' });
for (let i = 1; i <= 26; i++) P.push('正文段落 ' + i + '：用来把这一节撑到下一页。');
P.push({ text: '1.1 车辆详情查询', style: '2' });
P.push({ text: '第二段正文，用来验撤销与重做。' });
for (let i = 1; i <= 30; i++) P.push('正文段落 B' + i + '：继续把文档撑长。');
P.push({ text: '1.1.1 加车型配置', level: 2 });
P.push({ text: '1.2 车辆列表查询', style: '2' });
for (let i = 1; i <= 40; i++) P.push('尾段 ' + i + '。');
fs.writeFileSync(path.join(process.argv[2], 'doc_edit_fixture.docx'), makeDocx(P, { styles: true }));
console.log('[fixture] docx 已落进 ' + process.argv[2] + '（' + P.length + ' 段）');
" "$E2E_HERE/lib/make_docx.js" "$WSDIR" || { e2e_cleanup; exit 2; }

MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_SHOT_DIR="${MOWEN_SHOT_DIR:-$E2E_HERE/../tmp}" \
  NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/shot_doc_layout.js" "$WID"
RC=$?

e2e_cleanup
e2e_assert_port_free "$E2E_PORT" || exit 2
e2e_assert_port_free "$E2E_FPORT" || exit 2
exit "$RC"
