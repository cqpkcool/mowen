#!/usr/bin/env bash
# 一键验证：全局配置「开发环境」页签 —— 5 条工具链路径是 5 行「输入 + 选择文件」。
#
# 守护的硬指标（详见 verify_devenv_paths.js 头部注释）：
#   1) 5 个 schema 独立路径 input 不可回流；2) #devEnvPaths 是 5 行结构，每行都有选择按钮；
#   3) 保存按行写回各 config key 并落库；4) 选择按钮真的能弹选择器（标题点名该行）；
#   5) 「检测本机环境并填充」后 5 行仍在 + envDesc 整段生成。
#
# 用法：bash e2e/run_devenv_paths.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8483）
#   MOWEN_FAKE_PORT  假模型端口（默认 8482）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件，
#    否则测的是旧页面（假通过）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8611}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8610}"
DATA_DIR="$E2E_RUNDIR/.mowen-devenv-paths"

e2e_init "devenv_paths" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：本套件不生成任何东西，起它只为与其它套件同一套端口隔离口径
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_devenv_paths.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_devenv_paths.log" || exit 2

# ── 3. 建 worker（弹窗族挂在顶栏菜单上，需要一个已选中的 worker 才能进应用）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-devenv")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_devenv_paths.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "devenv_paths" "$RC" "$T0"
exit $RC
