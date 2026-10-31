#!/usr/bin/env bash
# 一键验证：出厂画布「PS 设计师」（loop 类型 ps-designer）在**真进程**里能不能真设计出 PS 图片。
#
# 与既有两层的分工（三层互不替代，红的意思完全不同）：
#   L1 Go 矩阵（services/engine_canvas_matrix_test.go）：把 agent 会话整个桩掉，
#      而且矩阵**没有把 ps-designer 列进去**——它连这张画布都没走过。
#   L2 canvas_flow：起真进程，但剧本只有 write_file + run_terminal_cmd，一条媒体工具都没碰。
#   本套件：真 server + 真媒体工具层 + 真磁盘字节，剧本走 image_draw/image_adjust/image_mask/
#      psd_edit/psd_read/psd_layer_export 六条出口，再用一把**与产品零共享代码**的独立 PNG 解码器
#      （e2e/lib/png_read.js）去核对落盘像素。
#
# 用法：bash e2e/run_ps_designer.sh
# ⚠️ 必须先构建一份**新** exe 再指过来（改过 Go 或前端而不重建，跑的就是旧包）：
#      cd src && go build -o ../tmp/ps_e2e/server.exe ./cmd/server
#      MOWEN_E2E_BIN=tmp/ps_e2e/server.exe bash e2e/run_ps_designer.sh
#    为什么不改成脚本里自己 go build：整套 e2e 序列（run_all.sh）就是要拿**同一份** exe 连跑几十个套件，
#    在这里偷偷重建会让别的套件跑到另一份二进制上。
#
# 环境变量：
#   MOWEN_E2E_BIN    待验证可执行文件（默认仓库根 server.exe —— 那是别人在跑的那份，别覆盖它）
#   MOWEN_E2E_PORT   测试服务端口（默认 8431）
#   MOWEN_FAKE_PORT  假模型端口（默认 8430）
#   NODE_BIN / NODE_MODULES   managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8431}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8430}"
DATA_DIR="$E2E_RUNDIR/.mowen-ps-designer"
WS_DIR="$E2E_RUNDIR/ps-ws"

e2e_init "ps_designer" || exit 2
e2e_require_bin || exit 2

# 新鲜度提示（不拦停）：源码比 exe 新 ⇒ 大概率跑的是改动前那份。
# 拦停交给下面 verify 侧的「/api/tools 里有没有那六条媒体工具」——那才是有后果的判据，
# 这条只是把「为什么全红」的第一嫌疑人先说出来。
# 用 node 而不是 find|head|sed：本机的精简 Git Bash 会缺 coreutils（见 harness.sh 的兜底段）。
# 路径从环境变量读，不当 node 的 argv 递：argv 里那枚 "$E2E_BIN" 会被 e2e 启动围栏
# （config 包 TestE2eLaunchSites*）读成「一条没带 --rootDir、也没交代托盘的常驻启动」，
# 而这一条起的其实是 node，只读文件不启服务。围栏按「= 右值」认非调用，故走 env。
# 必须写成**一行**的 node -e：本机（Git Bash + nvmd 的 node 垫片）会把带换行的 argv 悄悄吞掉，
# 多行那版退出码 0、stdout 空 —— 于是这条提示永远不响，全红时第一嫌疑人就没人说了。
if [ -z "${MOWEN_SKIP_FRESHNESS_WARN:-}" ]; then
  NEWER=$(FRESH_EXE="$E2E_BIN" FRESH_ROOT="$E2E_ROOT/src" "$E2E_NODE_BIN" -e 'const fs=require("fs"),p=require("path"),exe=process.env.FRESH_EXE,root=process.env.FRESH_ROOT,out=[];if(fs.existsSync(exe)){const st=fs.statSync(exe).mtimeMs;(function w(d){if(out.length>=3)return;for(const e of fs.readdirSync(d,{withFileTypes:true})){const f=p.join(d,e.name);if(e.isDirectory()){if(e.name!=="tmp"&&e.name!=="dist")w(f);}else if(e.name.endsWith(".go")&&fs.statSync(f).mtimeMs>st)out.push(f);if(out.length>=3)return;}})(root);}console.log(out.join("\n"));' 2>/dev/null)
  if [ -n "$NEWER" ]; then
    echo "[e2e][WARN] 有 .go 文件比待验 exe 更新，先重建再跑（否则测的是旧包）：" >&2
    for f in $NEWER; do echo "[e2e][WARN]   $f" >&2; done
  fi
fi

T0=$(e2e_now)

# ── 1. 假模型：必须会发真的媒体工具调用（其余假模型只会写文本或落 hello.js）
e2e_start_fake "$E2E_HERE/fake_llm_ps.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_ps.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_ps_designer.log" || exit 2

# ── 3. 建 worker：**必须显式给 workingDir**
#        留空时后端按 worker 名（含随机后缀）推导目录，套件就没法在磁盘上核对那六件产物。
mkdir -p "$WS_DIR"
WNAME="psdesigner"
# 命令体只放 ASCII：Git Bash 会把命令行参数按 GBK 重编码，中文 JSON 到 Go 侧就是坏的。
# 中文任务文本走的是 verify 里的 fetch（node 直发 UTF-8），不经这条 shell。
RAW=$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$E2E_PORT/api/ai/workers" \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"$WNAME\",\"role\":\"assistant\",\"workingDir\":\"$WS_DIR\",\"modelConfig\":{\"provider\":\"openai\",\"model\":\"fake-ps\",\"baseUrl\":\"http://127.0.0.1:$E2E_FPORT/v1\",\"apiKey\":\"sk-test\",\"thinking\":false,\"maxRetries\":0,\"timeoutMs\":180000,\"temperature\":0.7}}")
WID=$(printf '%s' "$RAW" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.id)}catch(e){console.log('')}})")
if [ -z "$WID" ]; then
  # 数据目录跨次复用 ⇒ 同名 worker 会撞 DUPLICATE_NAME。这里**复用**而不是清库：
  # 清库会把「跑一半被杀」的现场抹掉，而每次 run 都按 runId 精确取自己的 nodeRuns，旧数据不污染断言。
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
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_ps_designer.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "ps_designer" "$RC" "$T0"
exit $RC
