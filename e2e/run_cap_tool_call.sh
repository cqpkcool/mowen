#!/usr/bin/env bash
# 一键验证：能力自检弹窗的第四个页签「工具调用」——勾几枚工具、选一条模型配置、真发一轮，
# 看协议现场（出站声明 / finish_reason / 模型给的 tool_calls / 本仓执行结果 / 那条提醒会不会触发）。
#
# 守护的硬指标（详见 verify_cap_tool_call.js 头部注释）：
#   1) 真实入口一路走通：员工弹窗 →「能力」栏 →「工具测试…」→ 第四页签
#   2) 页签互斥：进「工具调用」时 #ctCallPanel 显形、#ctEmpty/#ctDetail 收着；切回「工具」时反过来
#   3) 左列是勾选不是「点开去测试」：点两行 → ct-li-picked 两枚、页脚「已勾选 2 枚工具」；再点一行 → 1
#   4) 出站声明的**线上**读数：假模型记下的每次请求里 parallel_tool_calls === false、tool_choice === "auto"、
#      tools 的枚数与名字就是勾选的那几枚（与页面一致性无关的第三方证据）
#   5) 两个调用的回包：结果区出现 finish_reason=tool_calls、两枚 tool_calls、两枚执行结果，且执行顺序
#      与模型给的顺序一致；「那条提醒」显示不触发
#   6) 自报调工具却一枚不给（ANNOUNCE 剧本）：结论与提醒行都显示「会触发」且执行枚数为 0
#   7) 参数残缺（CORRUPT 剧本）：被丢弃 1 枚、执行枚数 0、提醒显示**不触发**（dropped==0 那道闸）
#   8) console.error = 0、pageerror = 0
#
# 用法：bash e2e/run_cap_tool_call.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8490）
#   MOWEN_FAKE_PORT  假模型端口（默认 8491）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES  managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8490}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8491}"
DATA_DIR="$E2E_RUNDIR/.mowen-cap-tool-call"

e2e_init "cap-tool-call" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型（按请求里的 tools 回 tool_calls，剧本由提示词里的标记词选）
e2e_start_fake "$E2E_HERE/fake_llm_toolcall.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_capcall.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_capcall.log" || exit 2

# ── 3. 建 worker（打开能力自检弹窗的入口在员工弹窗里，没有 worker 进不去）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-capcall")" || exit 2

# ── 4. 值表里建一条指向假模型的配置：页面「模型配置」下拉读的是值表（GET /api/ai/config/models）。
#    名字带随机后缀，避免跨次复用数据目录时撞 DUPLICATE_NAME。
MC_NAME="fake-toolcall-$$-$RANDOM"
MC_RAW="$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$E2E_PORT/api/ai/config/models" \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"$MC_NAME\",\"provider\":\"openai\",\"model\":\"fake-toolcall\",\"baseUrl\":\"http://127.0.0.1:$E2E_FPORT/v1\",\"apiKey\":\"sk-test\",\"temperature\":0.2,\"maxTokens\":4096}")"
if ! printf '%s' "$MC_RAW" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{const o=JSON.parse(s);if(!o||o.ok===false)process.exit(1)}catch(e){process.exit(1)}})"; then
  echo "[e2e][FATAL] 建模型配置失败，原始响应："
  printf '%.600s\n' "$MC_RAW"
  e2e_cleanup
  exit 2
fi

# ── 5. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_E2E_FAKE_BASE="http://127.0.0.1:$E2E_FPORT" \
MOWEN_E2E_MODEL_NAME="$MC_NAME" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_cap_tool_call.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "cap_tool_call" "$RC" "$T0"
exit $RC
