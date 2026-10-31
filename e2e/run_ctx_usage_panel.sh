#!/usr/bin/env bash
# 一键验证：上下文用量那枚进度条 + 它的悬停窗体，逐格显示的就是后端 messages_compactions 那一行的读数（真进程 + 真浏览器）。
#
# 读面只有一个：dock 的「上下文用量」那一节 2026-09-24 已按裁定删除，#ctxDockBody / #btnReloadCtxUsage
# 随之消失 —— 所以本套件的快照读的是 #ctxGaugePop（renderCtxUsage 现在的唯一宿主），
# 触发读数靠「切员工」本身。改这一段时别再去展开那个不存在的 dock 节，那会变成一个进不去的前置。
#
# 守护的硬指标（详见 verify_ctx_usage_panel.js 头部注释）：
#   1) 那一行是**真跑出来的**：只跑真调度器与真模型请求，行由提交前那一次 CompressForSubmit 自己写；
#      契约测试吃的是自己播种的行，证明不了「提交前真的落了行、provider 回传真的走到了那一列」
#   2) 每一格的数都等于端点响应里对应的键：顶部百分比（真回传 ÷ 当次窗口）、进度条宽度与档位、
#      提交前估算、阈值、五格逐格、合计 —— DOM 与 JSON 在同一帧里比，接错列当场就红
#   3) null 与 0 分得开：连接器/技能两格排成「无读数 / —」，详情弹窗里也不写分母
#   4) 压过的员工才排「提交前压缩 N 次」与「估算误差」；没压过一句「未触发」，也不多排一行
#   5) 从未提交过的员工只有一句空态，一个数字格都不画（端点失败时不再退回本地兜底估算）
#   6) 输入框行右端那枚进度条（G*）：抓的是**真发出去的请求**（sessionId 就是回包那个会话，
#      不再是后端回落的 default 会话），没有读数时是灰「—」而不是 0%，
#      且悬停标题一句说全三件读数（已用量 / 总容量 / 百分比，2026-09-26 用户裁定）
#
# 为什么单独一个假模型（fake_llm_usage.js）：既有的十一个假模型 usage 全回 1，
# 面板顶部于是永远 0.0%、误差永远是个荒谬的大数，「分母算错」「误差串了旧值」两类回归在 1 面前看不出来。
#
# 用法：bash e2e/run_ctx_usage_panel.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8423）
#   MOWEN_FAKE_PORT  假模型端口（默认 8422）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件（否则测旧页面）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8423}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8422}"
DATA_DIR="$E2E_RUNDIR/.mowen-ctx-usage-panel"

e2e_init "ctx_usage_panel" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：非流式，usage.prompt_tokens 按请求规模给（见上方说明）
e2e_start_fake "$E2E_HERE/fake_llm_usage.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_usage.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_ctx_usage_panel.log" || exit 2

# ── 3. 三个员工：A 默认预算（不该压）、B 预算覆写成 400（该压）、C 从不提交（该没有读数行）
WID_A="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-ctxa")" || exit 2
WID_B="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-ctxb")" || exit 2
WID_C="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-ctxc")" || exit 2

# ── 4. 跑 Playwright 验证（对话与覆写配置都在验证脚本里通过 HTTP 驱动，端口只在 shell 里管）
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_FAKE_URL="http://127.0.0.1:$E2E_FPORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_ctx_usage_panel.js" "$WID_A" "$WID_B" "$WID_C"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_ctx_usage_panel.log" 25
  echo "[e2e] 附假模型收到的请求："
  curl -s -m 3 --noproxy '*' "http://127.0.0.1:$E2E_FPORT/__log" | head -c 800
  echo
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "ctx_usage_panel" "$RC" "$T0"
exit $RC
