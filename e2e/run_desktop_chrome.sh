#!/usr/bin/env bash
# 一键验证：桌面壳无边框形状的窗口把手（真进程 + headless Chromium，壳由页内假桥冒充）。
#
# 这一族分两半，本套件是**页面那一半**：
#   - Go 侧把 #mowen-shell=1&close=… 拼在跳转地址上、并把循环源的精确 origin 开进
#     BindingsAllowedOrigins —— 判据住在 src/internal/desktop/（纯函数用例 + 跨语言契约围栏）；
#   - 页面读到片段、长出三枚窗口钮与八条边框带、按下时投出对的那条裸消息 —— 就是这里。
# 中间那一环「换源之后 location.replace 到带片段的地址」只有真浏览器能跑：片段不出网络、
# 不进服务端日志，Go 侧的测试对它是盲的。
#
# ⚠️ 本套件的桥是假的（导航前把 window.chrome.webview.postMessage 换成一个数组收集器）。
#    它证「投出去的消息对不对」，证不了「壳收到之后窗口真的动没动」—— 后者在
#    scratch/frametest 那一轮真机实测里（拖动/缩放/最小化/最大化/藏起，27 项）。
#    两边合起来才是这一族；任何一边单独绿都不算，尤其是别拿这里的绿去答「能拖动吗」。
#
# 守护的硬指标（逐条见 verify_desktop_chrome.js 头部）：
#   C1/C9 开关是**片段**而不是「WebView2 桥在不在」：装了 Edge 的普通浏览器里那个桥同样存在，
#         拿它当判据会在浏览器标签上画出一条假把手 —— C9 故意带着假桥开一页来证这一条
#   C4/C10 同一枚关闭钮按 close= 的两个取值分别投 WH / Q，投错的一侧是「窗口没了进程还在」
#   C5b/C8b 拖动区与钮、与顶部缩放带的层序：按错一处就是 click 永远等不到 / 缩不动顶边
#   C7 八条带子各自投自己的边名（配错一条只有那一条边失灵，最难复现）
#   C8/C8a 界面真的贴到三条外沿（#71：空隙换来了什么 —— 顶部栏仍贴着窗口顶沿，没有凭空多出
#         一条常驻标题栏；四条缩放带各收细到 4px，且 ✕ 的右余量比带子宽）
#   C25    铺满整屏的那一族各自开着时，栏上那四个点（拖动区 + 三枚窗口钮）仍然归这条栏（#80）：
#         无边框壳里这条栏是唯一的把手，被弹窗盖住＝这张窗拖不动也关不掉，而且一条报错都不会有
#   C12~C16/C19 「把地址交给系统浏览器」那两层代理（#43）：五种该接的形状各一格
#         （跨源+_blank、跨源无 target、协议相对要补全成绝对地址、window.open 换成返回 null、
#          C18 那条**真**请求拿到 400 BAD_URL 而不是 403/404），三种不该接的各一格
#         （同源普通导航、mailto:、没有片段时 window.open 仍是原生的）
#         ⚠️ 页面那五格走一只截住 fetch 的探针 —— 真发就会在这台机器上起一个真浏览器
#   C20/C21 起进程前三道闸门里那两道在**真 TCP** 上的读数（由 Node 直接发请求，不走浏览器）：
#         无 Origin 一路走到白名单 = 400（放行的是路径而不是响应），带第三方 Origin = 403 NOT_SAME_ORIGIN。
#         这一对只能由 Node 造：浏览器里 Origin 与对端地址配不出这两种组合，而「对端根本不在本机」那一道
#         要真造就得把服务绑到非环回地址上（`ai.server.host`），所以那一道只在 Go 包测试的八种
#         `RemoteAddr` 形状里有覆盖 —— 结构限制，不是漏写。
#
# 用法：bash e2e/run_desktop_chrome.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8478）
#   MOWEN_FAKE_PORT  假模型端口（默认 8477）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件（否则测旧页面）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8478}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8477}"
DATA_DIR="$E2E_RUNDIR/.mowen-desktop-chrome"

e2e_init "desktop_chrome" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_chrome.log" || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_desktop_chrome.log" || exit 2

# 一个员工只为把应用带到正常可用状态：把手这一族不碰会话，但 C11 要在真初始化之后才算数。
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-chrome")" || exit 2

echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_desktop_chrome.js" "$WID"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_desktop_chrome.log" 25
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "desktop_chrome" "$RC" "$T0"
exit $RC
