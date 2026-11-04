#!/usr/bin/env bash
# 给《简历自动投递 · 使用指南》拍成套真浏览器截图（画布 / 求职档案 / 招聘源 / 审核队列 /
# 确认框 / 已投递），产物默认落 docs/workflow/images/。
#
# 与 verify_workflow.js 的分工：那一本是闸门（PASS/FAIL），这一份是相机。两者共用同一套
# 假看板与同一个投递引擎装配口，所以图里出现的读数与套件里验过的读数同一条形状。
#
# 用法：
#   bash e2e/shot_workflow_help.sh                  # 装配真引擎，拍 01~06
#   MOWEN_SHOT_NO_ENGINE=1 bash e2e/shot_workflow_help.sh   # 故意不装配引擎，只拍 07（需人工点名）
#
# 环境变量：
#   MOWEN_E2E_BIN        被测可执行文件（默认 ../server.exe；改过前端/Go 必须先重新构建）
#   MOWEN_E2E_PORT       被测服务端口（默认 8631）
#   MOWEN_FAKE_PORT      假模型端口（默认 8630）
#   MOWEN_E2E_BOARD_PORT 假看板端口（默认 8632）
#   MOWEN_SHOT_DIR       截图输出目录（默认 <repo>/docs/workflow/images）
#
# 退出码：0=该拍的都拍到 · 1=流程没走到「站点真收到」（文档不许配假图）· 2=环境/前置异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8631}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8630}"
E2E_BPORT="${MOWEN_E2E_BOARD_PORT:-8632}"
DATA_DIR="$E2E_RUNDIR/.mowen-wfhelp"
SHOT_DIR="${MOWEN_SHOT_DIR:-$E2E_HERE/../docs/workflow/images}"

e2e_init "wfhelp" || exit 2
e2e_require_bin || exit 2

e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_wfhelp.log" 200 4 || exit 2
e2e_start_fake "$E2E_HERE/fake_board.js" "$E2E_BPORT" "$E2E_RUNDIR/fake_board_wfhelp.log" || exit 2

rm -rf "$DATA_DIR"

# 投递引擎那一支：与 e2e/run_workflow.sh 第 15 节同一套三枚变量，缺一枚就只会停在 needs_human。
# MOWEN_SHOT_NO_ENGINE=1 时整段跳过——那是要拍「引擎没装配 → 需人工，且点名原因」这张图。
if [ "${MOWEN_SHOT_NO_ENGINE:-0}" != "1" ]; then
  export MOWEN_APPLYPILOT_BROWSER=playwright
  export NODE_PATH="$E2E_NODE_MODULES"
  CHROME="$("$E2E_NODE_BIN" -e "console.log(require(process.argv[1]).resolveChrome())" "$E2E_HERE/lib/harness.js" 2>/dev/null)"
  if [ -z "$CHROME" ]; then echo "[shot] no Chrome resolved: cannot shoot the delivery path"; exit 2; fi
  export MOWEN_CHROME="$CHROME"
fi

# 「提取简历」要问一次模型：值只走 ASCII（Git Bash 给原生 exe 的命令行按 GBK 重编码）。
export MOWEN_MOCK_REPLY='{"name":"zhang san","email":"zs@example.com","phone":"13800000000","location":"Shanghai","title":"Go engineer","years_exp":6,"skills":["Go","PostgreSQL"],"preferences":{"target_roles":["Go backend"],"locations":["Shanghai"],"remote_ok":true,"min_salary":300000,"exclude_words":[],"min_score":0.6,"max_per_company":2,"max_per_round":20}}'

e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_wfhelp.log" || exit 2
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-wfhelp")" || exit 2

echo "[shot] 运行截图脚本（NO_ENGINE=${MOWEN_SHOT_NO_ENGINE:-0}）"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_E2E_BOARD_BASE="http://127.0.0.1:$E2E_BPORT" \
MOWEN_SHOT_DIR="$SHOT_DIR" \
MOWEN_SHOT_REPORT="$E2E_RUNDIR/shot_workflow_help.json" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/shot_workflow_help.js" "$WID"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[shot] failed, server log tail:"
  e2e_tail_log "$E2E_RUNDIR/server_wfhelp.log" 25
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_BPORT"; then RC=2; fi

exit $RC
