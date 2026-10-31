#!/usr/bin/env bash
# 一键验证：会话刷新走「最新一页 + 上翻页」，一轮收尾的整帧重建只替换窗口。
#
# 守的是三条会静默失效的口径（对应用户提的「刷新不要一次性把所有消息渲染出来」）：
#   1) 刷新只发一次请求、只取最新一页 —— 长会话首屏不再整段重建（退化回去不报错，只会变慢）；
#   2) 滚到近顶按游标取更旧的一页并插到顶上 —— 游标不前进就是「同一页插两遍」，屏上出现重复消息；
#   3) 一轮结束的 DONE 帧只替换窗口那一段 —— 旧形状 innerHTML 整块清空会把用户刚翻上去看的
#      更旧行一起抹掉，而底部看上去完全正确，所以这条只能靠数 seq 集合，不能靠「有没有那句话」。
# 另加两条陈旧判据（会话归属 / 页够不够新）与「未落库的流式气泡必须被替换掉」各一格。
# 再加翻页查询的身份闸（HP-21~HP-26）：信封点名会话、别人的 sessionId 当场 403、
# 会话缺失回空页、回包之前切了 worker 就整页丢弃（HP-25 是同游标的对照，防「请求坏了才通过」）。
# 其中三条 HTTP 判据走 node 侧 fetch：页面里发 403 会让浏览器记一条 console.error，
# 撞上 HP-20 那条「console.error = 0」硬指标，把「闸真的拒绝了」误读成「页面出错了」。
# 每页有硬行数天花板之后页边界可以切在一轮中间，于是再加两格：每行带任务戳（HP-15b）、
# 半截轮不盖第二枚步骤收据（HP-15c）。
#
# 用法：bash e2e/run_history_paging.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8485）
#   MOWEN_FAKE_PORT  假模型端口（默认 8484）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）⚠️ 本脚本不 go build，改过后先自己构建
#   NODE_BIN / NODE_MODULES   managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8485}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8484}"
DATA_DIR="$E2E_RUNDIR/.mowen-history-paging"

e2e_init "history-paging" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型：纯文本回答、不调工具（本套件测的是「一次画多少行」，不是「画得对不对」；
#     工具调用会让每轮行数不可控，反而把 HP-0 那条前提判据弄成随机数）
export MOWEN_CANVAS_NODE="$E2E_NODE_BIN"
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_paging.log" 200 4 || exit 2

# ── 2. 被测服务（新数据目录 ⇒ 出厂画布按播种规则新建）
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_paging.log" || exit 2

# ── 3. 建 worker
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-paging")" || exit 2

# ── 4. 跑 Playwright 验证（脚本内部自己灌种子：先走一次真实发送拿到 sessionId，
#     再用同步 /chat 把会话灌到明显超过一页 —— 这条路不渲染，只写库，所以快）
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_history_paging.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "history_paging" "$RC" "$T0"
exit $RC
