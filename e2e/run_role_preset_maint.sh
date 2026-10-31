#!/usr/bin/env bash
# 一键验证：角色预设维护的「列表覆盖区 + 叠在上面的两张弹式录入窗体（AI 新建 / 编辑）+ 默认工具」。
#
# 与 Go 侧围栏的分工（src/internal/web/role_preset_default_tools_fence_test.go）：
#   静态围栏盯「HTML 接线 + 跨语言键名 + 种子工具名真实性 + 路由三处拼串」，本套件盯运行时真相 ——
#   搜索框读的是 previousElementSibling，DOM 被重排后静态字符串照样对得上、功能已经哑；
#   「重名在调模型前拦下」在 Go 单测里看 stub 有没有被调，在这里看用户等多久才看到报错。
#
# 守护的硬指标（详见 verify_role_preset_maint.js 头部注释）：
#   1) 三条内置预设的「默认工具」格 = 后端 defaultTools 条数，且三条都真的非空
#   2) 新建只要一个角色名：那张窗体只有两个输入框，其余字段由假模型的 tool_call 生成后直接落库，
#      并且落库的 name 是用户打的那个（假模型故意给了另一个名字）
#   3) 假模型给的幻觉工具名被丢弃并播报，界面上勾不出的名字不会进默认工具
#   4) 模型不按 function calling 产出时：报错留在那张新建窗体里，库里一行都不多
#   5) 重名报错快于一次模型调用（= 真的没花钱去调模型），且留在新建窗体里
#   6) 两张窗体都是浮在列表覆盖区上的一张居中卡片（列表不被关）：卡片自己的 foot 带钮，
#      那枚 × 只收自己一层；编辑窗里第一个输入框在卡片可视区内，提示词随内容长高并计数
#   7) 工具面板真渲染、搜索框真过滤、展开按钮真生效
#   8) 「不限制」与「限制但零工具」两种状态过完 HTTP 之后仍分得开（null vs []）
#   9) 套用到员工弹窗时真把员工的工具勾选改成预设那份；「不限制」的预设一格都不动
#
# 用法：bash e2e/run_role_preset_maint.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8425）
#   MOWEN_FAKE_PORT  假模型端口（默认 8424）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件，
#    否则测的是旧页面（假通过）。构建：go build -o server.exe ./src/cmd/server
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8425}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8424}"
DATA_DIR="$E2E_RUNDIR/.mowen-role-preset-maint"
# 假模型每次回复前真等这么久。verify 脚本拿它当「有没有去调模型」的尺子，两边必须是同一个数。
FAKE_DELAY="${MOWEN_FAKE_DELAY:-1400}"

e2e_init "role_preset_maint" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：必须会吐 create_role_preset 的 tool_calls（通用那份 fake_llm.js 只会回声文本）
e2e_start_fake "$E2E_HERE/fake_llm_preset.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_rpm.log" "$FAKE_DELAY" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_role_preset_maint.log" || exit 2

# ── 3. 全局默认模型指向假模型。
# AI 新建走的是「基础信息维护 → 模型配置」里那份全局默认（角色预设不属于任何员工），
# 不配它路由会以「还没有配置全局默认模型」直接拒绝 —— 那是夹具缺东西，不是产品坏了。
GM_RAW=$(curl -s -m 10 --noproxy '*' -X PUT "http://127.0.0.1:$E2E_PORT/api/ai/config/model" \
  -H 'Content-Type: application/json' \
  -d "{\"provider\":\"openai\",\"model\":\"fake-preset\",\"baseUrl\":\"http://127.0.0.1:$E2E_FPORT/v1\",\"apiKey\":\"sk-test\",\"thinking\":false,\"maxRetries\":0,\"timeoutMs\":60000}")
if ! printf '%s' "$GM_RAW" | grep -q '"fake-preset"'; then
  echo "[e2e] 设置全局默认模型失败，原始响应："
  printf '%.600s\n' "$GM_RAW"
  e2e_cleanup
  exit 2
fi
echo "[e2e] 全局默认模型 = fake-preset @ :$E2E_FPORT（延迟 ${FAKE_DELAY}ms）"

# ── 4. 建 worker（第 12~14 步要在员工弹窗里套用预设）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-role-preset")" || exit 2

# ── 5. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_FAKE_DELAY="$FAKE_DELAY" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_role_preset_maint.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "role_preset_maint" "$RC" "$T0"
exit $RC
