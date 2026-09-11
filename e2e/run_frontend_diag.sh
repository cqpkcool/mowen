#!/usr/bin/env bash
# 一键验证：前端调试日志「默认静默 + 可观测性不丢 + 开关可回切」。
#
# 守护的硬指标（app.js 文件头声明，此前从未被真正断言过）：
#   console.error = 0   pageerror = 0
#
# 用法：bash e2e/run_frontend_diag.sh
# 可选环境变量：
#   MOWEN_E2E_PORT      测试服务端口（默认 8397）
#   MOWEN_FAKE_PORT     假模型端口（默认 8396）
#   MOWEN_E2E_BIN       待验证的可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES   managed node 与模块目录
#
# 会自建隔离数据目录（e2e/.run/.mowen），不污染仓库根的 worker.db；
# 结束（或中断）时自动停掉假模型与测试服务。
set -u

# pwd -W：Git Bash 下取 Windows 风格路径（/d/... 传给 Windows node 会因无法识别而 MODULE_NOT_FOUND）
cd "$(dirname "$0")" || exit 2
HERE="$(pwd -W 2>/dev/null)"
[ -z "$HERE" ] && HERE="$(pwd)"
cd "$HERE/.." || exit 2
ROOT="$(pwd -W 2>/dev/null)"
[ -z "$ROOT" ] && ROOT="$(pwd)"
cd "$HERE" || exit 2

PORT="${MOWEN_E2E_PORT:-8397}"
FPORT="${MOWEN_FAKE_PORT:-8396}"
BIN="${MOWEN_E2E_BIN:-$ROOT/server.exe}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_MODULES="${NODE_MODULES:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"

RUNDIR="$HERE/.run"
mkdir -p "$RUNDIR"
PIDS=()

cleanup() {
  for pid in "${PIDS[@]:-}"; do
    [ -n "$pid" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$pid" /F >/dev/null 2>&1
  done
}
trap cleanup EXIT

if [ ! -f "$BIN" ]; then
  echo "[e2e] 找不到可执行文件: $BIN"; echo "[e2e] 先构建： cd src && go build -o ../server.exe ./cmd/server"; exit 2
fi

# ── 1. 假模型（快速档：0.2s/token × 4，缩短单轮耗时）
echo "[e2e] 启动假模型 :$FPORT"
"$NODE_BIN" "$HERE/fake_llm.js" "$FPORT" 200 4 > "$RUNDIR/fake_llm_diag.log" 2>&1 &
PIDS+=($!)
sleep 2
curl -s -m 3 --noproxy '*' "http://127.0.0.1:$FPORT/__hit" >/dev/null || { echo "[e2e] 假模型未就绪"; tail -5 "$RUNDIR/fake_llm_diag.log"; exit 2; }

# ── 2. 测试服务（隔离数据目录；必须禁代理，否则 Go 调本地假模型会走系统代理而 connect refused）
echo "[e2e] 启动测试服务 :$PORT（数据目录 $RUNDIR/.mowen）"
( cd "$RUNDIR" && \
  NO_PROXY="127.0.0.1,localhost" no_proxy="127.0.0.1,localhost" \
  MOWEN_PORT="$PORT" "$BIN" > "$RUNDIR/server_diag.log" 2>&1 ) &
PIDS+=($!)
for i in $(seq 1 20); do
  curl -s -m 2 --noproxy '*' "http://127.0.0.1:$PORT/api/ai/workers" >/dev/null 2>&1 && break
  sleep 1
done
curl -s -m 3 --noproxy '*' "http://127.0.0.1:$PORT/api/ai/workers" >/dev/null || { echo "[e2e] 服务未就绪"; tail -10 "$RUNDIR/server_diag.log"; exit 2; }

# ── 3. 建 worker（模型指向假模型）
# 名字带随机后缀：数据目录 e2e/.run/.mowen 会跨次复用，重名会被服务端以 DUPLICATE_NAME 拒绝
WNAME="e2e-diag-$$-$RANDOM"
WRAW=$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$PORT/api/ai/workers" \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"$WNAME\",\"role\":\"assistant\",\"modelConfig\":{\"provider\":\"openai\",\"model\":\"fake-1\",\"baseUrl\":\"http://127.0.0.1:$FPORT/v1\",\"apiKey\":\"sk-test\",\"thinking\":false,\"maxRetries\":0,\"timeoutMs\":120000,\"temperature\":0.7}}")
WID=$(echo "$WRAW" | "$NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.id)}catch(e){console.log('')}})")
if [ -z "$WID" ]; then echo "[e2e] 创建 worker 失败，原始响应："; echo "$WRAW" | head -c 500; exit 2; fi
echo "[e2e] worker = $WID"

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$PORT" \
NODE_PATH="$NODE_MODULES" "$NODE_BIN" "$HERE/verify_frontend_diag.js" "$WID"
RC=$?

echo "[e2e] 退出码 = $RC"
exit $RC
