#!/usr/bin/env bash
# 一键验证：知识节点「数据目录」与「工具测试」表单里的路径字段，右侧选择按钮的行为。
#
# 守护的硬指标（详见 verify_path_pickers.js 头部注释）：
#   1) knowledge 节点「配置」栏的「数据目录」右侧有一颗「选择目录」，真点得到
#   2) 选择器起根目录 = 本 worker 的工作目录（不是全局工作区），且叠在节点弹窗之上
#   3) 选中目录回填输入框；再打开以当前值为起点；保存后 workConfig.kbRootPath 就是它
#   4) 工具测试表单：target_file →「选择文件」、target_directory / paths →「选择目录」
#   5) 选择器根目录同样是 worker 工作目录；选中值同步进 JSON 参数
#   6) 取消不改值；数组键（create_dirs 的 paths）是追加而不是覆盖
#   7) console.error = 0、pageerror = 0
#
# 用法：bash e2e/run_path_pickers.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8627）
#   MOWEN_FAKE_PORT  假模型端口（默认 8626）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件，
#    否则测的是旧页面（假通过）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8627}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8626}"
DATA_DIR="$E2E_RUNDIR/.mowen-path-pickers"

e2e_init "path_pickers" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型（本套件不生成任何东西，起它只为与其它套件同一套端口隔离口径）
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_path_pickers.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_path_pickers.log" || exit 2

# ── 3. 建 worker（两处入口都要一个已选中的 worker；「根目录 = 工作目录」也按它认）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-path-pickers")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_path_pickers.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "path_pickers" "$RC" "$T0"
exit $RC
