#!/usr/bin/env bash
# 一键验证：出厂画布在**真进程**里的交付链（L2）。
#
# 与 L1（Go 侧 services/engine_canvas_matrix_test.go）的分工：
#   L1 把 agent 会话整个桩掉 ⇒ 证明「引擎按画布走位、工具调用不被画布吞掉、熔断/判负有没有如实播报」；
#   L2 起真 server + 真工具层 + 真 node ⇒ 证明「write_file 真落盘、node 真跑出 stdout、
#   javac 失败真回喂进下一轮模型上下文」。这两层互不替代，红的意思完全不同。
#
# 四条链：standard×写JS、standard×写JS(带引号路径)、standard×写Java（本机没有 JDK，命令必然失败）、react×写JS。
#
# 用法：bash e2e/run_canvas_flow.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8421）
#   MOWEN_FAKE_PORT  假模型端口（默认 8420）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES   managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8421}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8420}"
DATA_DIR="$E2E_RUNDIR/.mowen-canvas-flow"
WS_DIR="$E2E_RUNDIR/canvas-ws"

e2e_init "canvas_flow" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：必须会发真工具调用（其余假模型只走内存里的产物，落不了盘）
# 剧本里的 `node hello.js` 用绝对解释器路径：本机 PATH 上的 node 是 nvmd 的 shim，它自己 chdir
# 到版本根目录 ⇒ 相对脚本会被解析到别处（实测 `Cannot find module 'D:\...\workspace\hello.js'`）。
# 那是 shim 行为不是被测系统的缺陷（产品工具层用 cmd.exe /D + cmd.Dir 钉住了 cwd），
# 但夹具若不自证清白，这条就会变成一个永远修不红的假 FAIL。
export MOWEN_CANVAS_NODE="$E2E_NODE_BIN"
e2e_start_fake "$E2E_HERE/fake_llm_canvas.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_canvas.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_canvas_flow.log" || exit 2

# ── 3. 建 worker：**必须显式给 workingDir**
#        留空时后端会按 worker 名（含随机后缀）推导目录，套件就没法在磁盘上核对产物；
#        固定目录又能让「文件真落盘」这条断言有唯一坐标。
mkdir -p "$WS_DIR"
WNAME="canvasflow"
RAW=$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$E2E_PORT/api/ai/workers" \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"$WNAME\",\"role\":\"assistant\",\"workingDir\":\"$WS_DIR\",\"modelConfig\":{\"provider\":\"openai\",\"model\":\"fake-1\",\"baseUrl\":\"http://127.0.0.1:$E2E_FPORT/v1\",\"apiKey\":\"sk-test\",\"thinking\":false,\"maxRetries\":0,\"timeoutMs\":120000,\"temperature\":0.7}}")
WID=$(printf '%s' "$RAW" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.id)}catch(e){console.log('')}})")
if [ -z "$WID" ]; then
  # 数据目录跨次复用 ⇒ 同名 worker 会撞 DUPLICATE_NAME。这里**复用**而不是清库：
  # 每次 run 都按 runId 精确取自己的 nodeRuns，旧数据不会污染断言；清库反而会把「跑一半被杀」的现场抹掉。
  WID=$(curl -s -m 10 --noproxy '*' "http://127.0.0.1:$E2E_PORT/api/ai/workers" | "$E2E_NODE_BIN" -e "
    let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{
      let list=[];try{list=(JSON.parse(s).data)||[]}catch(e){}
      const hit=(list.workers||list).find(w=>w&&w.name==='$WNAME');
      console.log(hit?hit.id:'');
    })")
fi
if [ -z "$WID" ]; then
  echo "[e2e][FATAL] 创建/复用 worker 失败，原始响应：" >&2
  printf '%.600s\n' "$RAW" >&2
  exit 2
fi
echo "[e2e] worker = $WID  工作目录 = $WS_DIR" >&2

# ── 4. 跑断言
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_E2E_FAKE="http://127.0.0.1:$E2E_FPORT" \
MOWEN_E2E_WS="$WS_DIR" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_canvas_flow.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "canvas_flow" "$RC" "$T0"
exit $RC
