#!/usr/bin/env bash
# 一键验证：worker.config["modelRetryCount"] 真实控制模型调用失败重试次数。
#
# 核心命题：UI 里把「模型调用失败重试次数」配成 2 后，运行期必须真的重试 2 次
#（提示为 "正在重试（1/2）" / "正在重试（2/2）"），而不是被引擎硬封顶为 3 次。
#
# 用法：bash e2e/run_model_retry.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8393）
#   MOWEN_FAKE_PORT  假模型端口（默认 8392）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES   managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

# ── 套件专属配置
E2E_PORT="${MOWEN_E2E_PORT:-8393}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8392}"
DATA_DIR="$E2E_RUNDIR/.mowen-model-retry"

e2e_init "model-retry" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型：前 2 次请求断开连接，第 3 次成功
#    参数：端口 failCount
FAIL_COUNT=2
e2e_start_fake "$E2E_HERE/fake_retry_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_model_retry.log" "$FAIL_COUNT" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_model_retry.log" || exit 2

# ── 3. 建 worker
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-retry")" || exit 2

# ── 4. 更新 worker.config["modelRetryCount"] = 2
#    这是本测试的关键变量；e2e_create_worker 创建时未带 config，因此显式 PUT 覆盖。
echo "[e2e] 设置 worker.config[modelRetryCount] = $FAIL_COUNT" >&2
raw=$(curl -s -m 10 --noproxy '*' -X PUT "http://127.0.0.1:$E2E_PORT/api/ai/workers/$WID" \
  -H 'Content-Type: application/json' \
  -d "{\"config\":{\"modelRetryCount\":$FAIL_COUNT}}")
ok=$(printf '%s' "$raw" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).ok===false?'false':'true')}catch(e){console.log('false')}})")
if [ "$ok" != "true" ]; then
  echo "[e2e] 更新 worker config 失败，原始响应："
  printf '%s\n' "$raw" | head -c 600
  exit 2
fi

# ── 5. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_model_retry.js" "$WID"
RC=$?

# ── 6. 收尾：先杀进程，再断言端口真的释放了
e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "model_retry" "$RC" "$T0"
exit $RC
