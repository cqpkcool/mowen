#!/usr/bin/env bash
# 一键验证：e2e 基座自身的原语是否可信（用「反例」自证，而非只看它能通过）。
#
# 为什么单独成一个套件：
#   R7 的核心主张是「用 DOM 计数替代 indexOf 才能发现重复气泡」。
#   如果这条 counting 逻辑本身写错（比如选择器写成 .tmsg 而非 .tmsg.user），
#   defer_render 里那些「恰好 1 个」的断言会永远 PASS —— 看起来在守护，实际零设防。
#   所以基座的计数/拼接/Chrome 解析必须在【合成 DOM】上先自证能被证伪。
#
# 本套件不需要被测服务与假模型，只需要 Chromium，因此跑得很快。
#
# 用法：bash e2e/run_harness_selfcheck.sh
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

e2e_init "harness-selfcheck" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)
# ── 步骤 0：R-6 静态守卫（同名函数声明后者静默覆盖），零依赖、最快，失败就直接退出。
# 它必须先跑两件事：先让守卫【自证有牙齿】（--selftest 在合成夹具 + 真实语料上断言自己不是空跑），
# 再扫真语料。2026-09-22 的教训：守卫的 strip 用顺序正则，字符串/注释互相造洞，
# 结果对 app.js 里 95/480 个顶层 function 声明（openWorkerModal、saveWorker、renderSessions…）完全看不见 ——
# 一条静默失明的守卫比没有守卫更糟，它让所有人以为 R-6 被守着。牙齿断言现在是常驻的。
echo "[e2e] 静态守卫自证：check_dup_functions.js --selftest"
"$E2E_NODE_BIN" "$E2E_HERE/check_dup_functions.js" --selftest
if [ $? -ne 0 ]; then
  e2e_report "harness_selfcheck" 1 "$T0"
  exit 1
fi

echo "[e2e] 静态守卫：重复函数声明检查（含 split/ 分片拼接视图）"
"$E2E_NODE_BIN" "$E2E_HERE/check_dup_functions.js"
if [ $? -ne 0 ]; then
  e2e_report "harness_selfcheck" 1 "$T0"
  exit 1
fi

echo "[e2e] 运行基座自检（无需被测服务）"
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_harness_selfcheck.js"
RC=$?

e2e_report "harness_selfcheck" "$RC" "$T0"
exit $RC
