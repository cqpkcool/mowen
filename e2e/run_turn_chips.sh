#!/usr/bin/env bash
# 一键验证：聊天轮次脚部的「步骤 i / n」+「N 个文件已修改」两枚芯片（真进程 + 真浏览器）。
#
# 守护的硬指标（详见 verify_turn_chips.js 头部注释）：
#   1) 步骤芯片在轮次**进行中**就出现并带真在转的 spinner，收尾后结算成 3/3 且零残留转圈
#   2) 文件芯片只在轮次收尾后出现，且统计的是 run_terminal_cmd 用 shell 重定向写下的文件
#      —— 工具层看不见这次写盘，只有影子 git 快照量得到，这是该设计相对「数工具参数」多出来的部分
#   3) 一轮只有一枚步骤芯片、一行脚部（实时芯片由历史芯片接管，不并存）
#   4) 点击展开/收起真的改变弹层可见性（类名与 CSS 选择器脱钩时 display 纹丝不动）
#   5) 刷新后两枚芯片由库里重建；零 todo / 零改动的轮次绝不新增芯片
#
# 为什么单独一个假模型（fake_llm_steps.js）：需要的是「四步按序的工具调用 + 真流式 tool_calls 分片」，
# fake_llm.js 的随机文本回包既触发不了 todo_write，也量不出影子快照。
#
# 用法：bash e2e/run_turn_chips.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8417）
#   MOWEN_FAKE_PORT  假模型端口（默认 8416）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件（否则测旧页面）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8417}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8416}"
DATA_DIR="$E2E_RUNDIR/.mowen-turn-chips"

e2e_init "turn_chips" || exit 2
e2e_require_bin || exit 2

# ── 0. 本机没有 git 时影子快照不可用 ⇒ 文件芯片必然缺席。这是环境前提，提前 fail-fast，
#       否则跑完只看到「C6 文件芯片不存在」，会被误读成功能缺陷。
if ! command -v git >/dev/null 2>&1; then
  echo "[e2e] 本机没有 git，影子快照不可用（文件芯片无从生成），无法验证本套件"
  exit 2
fi

T0=$(e2e_now)

# ── 1. 假模型：四步剧本（todo_write → shell 写盘 → todo_write → 文本收尾），全程真 SSE 分片
e2e_start_fake "$E2E_HERE/fake_llm_steps.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_steps.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_turn_chips.log" || exit 2

# ── 3. 建 worker：出厂 standard 画布即 start→model→branch→{tools→compact→model | end}，
#       工具白名单默认全开，todo_write / run_terminal_cmd 都能真执行 —— 不必重置模板。
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-chips")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_FAKE_URL="http://127.0.0.1:$E2E_FPORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_turn_chips.js" "$WID"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_turn_chips.log" 25
  echo "[e2e] 附假模型剧本："
  curl -s -m 3 --noproxy '*' "http://127.0.0.1:$E2E_FPORT/__log" | head -c 800
  echo
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "turn_chips" "$RC" "$T0"
exit $RC
