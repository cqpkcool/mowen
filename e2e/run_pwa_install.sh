#!/usr/bin/env bash
# 一键验证：前端作为可安装桌面壳（PWA）成立，且 service worker 接管后不打断流式（真进程 + 真浏览器）。
#
# 守护的硬指标（详见 verify_pwa_install.js 头部注释）：
#   1) manifest / sw.js / 三枚图标走 StaticHandler 兜底分支时，Content-Type 与字节都对
#   2) Chromium 自己的安装判定错误清单为空（Page.getInstallabilityErrors）—— 「可安装」唯一地面真值
#   3) beforeinstallprompt 真发出来，且前端「更多」里那枚菜单项跟着变可见
#   4) 页面确实被 SW 接管（controller 非空）后，助手回复仍逐段增长 —— 本批次唯一改了请求路径的动作
#
# ⚠️ 为什么必须用持久化 profile：playwright 默认起无痕上下文，Chromium 对无痕站点直接判
#    in-incognito、永不发 beforeinstallprompt（实测）。那一格会在与产品无关的前提上恒红，
#    所以这里给每次运行一个空白临时 profile（每次开头删掉，避免上一轮的 SW 让 P10 白过）。
#
# 用法：bash e2e/run_pwa_install.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8471）
#   MOWEN_FAKE_PORT  假模型端口（默认 8470）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件（否则测旧页面）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8471}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8470}"
DATA_DIR="$E2E_RUNDIR/.mowen-pwa-install"
PROFILE_DIR="$E2E_RUNDIR/pwa-profile"

e2e_init "pwa_install" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 0. 空白 profile：SW 注册状态随 profile 持久，残留会让「首次导航后 controller 仍为空」这条
#       真实路径被跳过，P10 就在测上一轮的缓存。
rm -rf "$PROFILE_DIR" 2>/dev/null
mkdir -p "$PROFILE_DIR" || { echo "[e2e] 建不出 profile 目录：$PROFILE_DIR"; exit 2; }

# ── 1. 假模型：流式，用户消息含 SLOW → 1.5s/token × 6，够把逐段增长与「一次到位」区分开
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_pwa.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_pwa_install.log" || exit 2

# ── 3. 一个员工就够（P11 只要一条能发消息的会话）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-pwa")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_pwa_install.js" "$WID" "$PROFILE_DIR"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_pwa_install.log" 25
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "pwa_install" "$RC" "$T0"
exit $RC
