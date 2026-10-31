#!/usr/bin/env bash
# 一键验证：dock「文件」面板那一列 = 就地开合的目录树（用户 2026-10-25 裁定「右边的树型改成图三那种」）。
#
# 守护的硬指标（逐条对应 verify_file_tree.js）：
#   1) 栏顶那排功能钮整排不存在（新建文件/新建目录/打开/刷新/切换目录），动作只剩右键菜单一条入口
#   2) 行是平的：无圆角、无边框、无底色；行内不再嵌按钮
#   3) 图标 16×16（IDEA 默认档），且**画的是文件夹形/竖页形**（量轮廓长宽比，不量盒子）
#   4) 选中态只让名字转那支蓝（--list-sel，不是局部 --accent），图标保持类型色只提亮；行本身不得出现底色
#   5) 图标按类型上色（目录蓝 / 脚本黄 / 网页绿 / 表外正文色），色号只有 style.css/03 那四条出处
#   6) 树形三件事：目录行带三角、子层懒拉并就地长在下面、逐层缩进 14px；`..` 那一行没有长回来
#   6b) 三类右键目标（目录行 / 文件行 / 空白处）各给各的条目，三类都给「刷新」，点条目真走到产品分发
#   7) 菜单只有一枚元素（共用实现，不存在第二份），Escape 能收起
#   8) 选中态承重：↑/↓ 换选中、Enter 打开选中的那份、Delete 问的是选中的那份（都走同一条分发）
#   9) console.error = 0、pageerror = 0
#
# 用法：bash e2e/run_file_tree.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8460）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）⚠️ 本脚本不 go build
#   NODE_BIN / NODE_MODULES  managed node 与模块目录
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8460}"
DATA_DIR="$E2E_RUNDIR/.mowen-file-tree"
WS_DIR="$E2E_RUNDIR/file-tree-ws"

e2e_init "file_tree" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 被测服务（本套件一轮模型都不打：只看列表那一层的形状与菜单分发）
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_file_tree.log" || exit 2

# ── 2. 工作目录夹具：一枚目录 + 三枚文件，右键两类目标各要有一个真落点。
#      三枚文件的扩展名各走图标染色的一条分支（.js 脚本黄 / .html 网页绿 / .txt 表外正文色），
#      少一枚就是「那一支色没人量」——整族染成同一支也不会红。
#      每次重建，名字带 $$-$RANDOM：数据根是复用的，固定 worker 名会在第二轮撞
#      DUPLICATE_NAME（表现是整格 ERROR，看着像产品坏了）。
rm -rf "$WS_DIR"
mkdir -p "$WS_DIR/flat_rows_dir"
# 目录里放一枚子文件：树形那一族要靠它量「子层懒拉 + 缩进 +14px」。
printf 'inner fixture\n' > "$WS_DIR/flat_rows_dir/inner.txt"
printf 'flat rows fixture\n' > "$WS_DIR/note.txt"
printf '// flat rows fixture\n' > "$WS_DIR/app.js"
printf '<!doctype html>\n' > "$WS_DIR/index.html"
WNAME="flat-rows-$$-$RANDOM"
RAW=$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$E2E_PORT/api/ai/workers" \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"$WNAME\",\"role\":\"assistant\",\"workingDir\":\"$WS_DIR\"}")
WID=$(printf '%s' "$RAW" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.id)}catch(e){console.log('')}})")
if [ -z "$WID" ]; then
  echo "[e2e][FATAL] 创建 worker 失败，原始响应：" >&2
  printf '%.600s\n' "$RAW" >&2
  exit 2
fi
echo "[e2e] worker = $WID  工作目录 = $WS_DIR" >&2

# ── 3. 跑断言
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_file_tree.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi

e2e_report "file_tree" "$RC" "$T0"
exit $RC
