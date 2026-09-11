#!/usr/bin/env bash
# 一键验证：上下文压缩后，「防失忆注入块」是否真的留在模型上下文里。
#
# 对应事故根因（2026-09-10）：压缩把「我刚创建了哪个文件」一并摘要掉 →
# 模型失忆 → 把工作区里自己刚产出的文件当成「不存在」→ 从头重建整个交付物。
# 本脚本断言压缩后上下文同时携带 [历史摘要] / [原始需求] / [工作台账]，
# 且整轮 write_file 只调用一次（没有重复重建）。
#
# 用法：bash e2e/run_compaction_ledger.sh
# 可选环境变量：
#   MOWEN_E2E_PORT      测试服务端口（默认 8397 起，见下）
#   MOWEN_FAKE_PORT     假模型端口（默认 8396）
#   MOWEN_E2E_BIN       待验证的可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES   managed node 与模块目录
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

# ── 1. 假模型（压缩场景专用）
echo "[e2e] 启动假模型 :$FPORT"
"$NODE_BIN" "$HERE/fake_llm_compaction.js" "$FPORT" > "$RUNDIR/fake_llm_compaction.log" 2>&1 &
PIDS+=($!)
sleep 2
curl -s -m 3 --noproxy '*' "http://127.0.0.1:$FPORT/__hit" >/dev/null || { echo "[e2e] 假模型未就绪"; tail -5 "$RUNDIR/fake_llm_compaction.log"; exit 2; }

# ── 2. 测试服务（隔离数据目录；MOWEN_DEBUG_LOG=1 打开压缩事件落盘；必须禁代理）
echo "[e2e] 启动测试服务 :$PORT（数据目录 $RUNDIR/.mowen）"
rm -rf "$RUNDIR/.mowen/debug"
( cd "$RUNDIR" && \
  NO_PROXY="127.0.0.1,localhost" no_proxy="127.0.0.1,localhost" \
  MOWEN_DEBUG_LOG=1 MOWEN_PORT="$PORT" "$BIN" > "$RUNDIR/server_compaction.log" 2>&1 ) &
PIDS+=($!)
for i in $(seq 1 20); do
  curl -s -m 2 --noproxy '*' "http://127.0.0.1:$PORT/api/ai/workers" >/dev/null 2>&1 && break
  sleep 1
done
curl -s -m 3 --noproxy '*' "http://127.0.0.1:$PORT/api/ai/workers" >/dev/null || { echo "[e2e] 服务未就绪"; tail -10 "$RUNDIR/server_compaction.log"; exit 2; }

# ── 3. 建 worker（模型指向假模型）
# 名字带随机后缀：数据目录 e2e/.run/.mowen 会跨次复用，重名会被服务端以 DUPLICATE_NAME 拒绝。
# 压缩预算在 verify 脚本里通过 PUT /config 覆盖，这里只保证模型可达。
WNAME="e2e-compact-$$-$RANDOM"
WRAW=$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$PORT/api/ai/workers" \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"$WNAME\",\"role\":\"assistant\",\"modelConfig\":{\"provider\":\"openai\",\"model\":\"fake-1\",\"baseUrl\":\"http://127.0.0.1:$FPORT/v1\",\"apiKey\":\"sk-test\",\"thinking\":false,\"maxRetries\":0,\"timeoutMs\":120000,\"temperature\":0.7}}")
WID=$(echo "$WRAW" | "$NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.id)}catch(e){console.log('')}})")
if [ -z "$WID" ]; then echo "[e2e] 创建 worker 失败，原始响应："; echo "$WRAW" | head -c 500; exit 2; fi
echo "[e2e] worker = $WID"

# ── 4. 跑验证脚本
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$PORT" \
MOWEN_FAKE_URL="http://127.0.0.1:$FPORT" \
MOWEN_E2E_DEBUG="$RUNDIR/.mowen/debug" \
NODE_PATH="$NODE_MODULES" "$NODE_BIN" "$HERE/verify_compaction_ledger.js" "$WID"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 失败，附服务端日志尾部："
  tail -20 "$RUNDIR/server_compaction.log"
fi

echo "[e2e] 退出码 = $RC"
exit $RC
