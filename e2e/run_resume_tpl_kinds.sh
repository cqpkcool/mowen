#!/usr/bin/env bash
# 一键验证：上传格那四种文档（HTML / PDF / Word / PPT）各走各的路，
# 「先转成 HTML → 再整理成模板语法 + 配套数据 JSON」这一条在真服务 + 真磁盘 + 真模型替身上都成立，
# 落盘的每一份都是**能渲染的 HTML 模板**（不是原文档、不是一副渲不出内容的空壳）。
#
# 与 run_resume_tpl_upload.sh 的分工：那一套量面板那一层（表单形状、同步等待、传完即选中、删除）；
# 这一套量文档类型那一层——同一个按钮接进来的四种字节，走四条不同的「转成 HTML」的路，
# 而这四条只有真进程跑得出结果：
#   · PDF 那一趟到底有没有把**页面图**发进模型请求（漂成 0 张＝模型凭文件名编一份 HTML，
#     界面上完全看不出来，只有替身那一侧的账能证明）；
#   · 真 pptx 转出来的 HTML 会不会大到被整理那趟的 512KB 上限挡回（内联 base64 那一手就是为此）；
#   · 四类文档各自的源串在模型输入里的「在/不在」——PDF 给的是图，所以**搜不到**才是对的。
#
# 用法：bash e2e/run_resume_tpl_kinds.sh
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件（假通过）。
#      cd src && CGO_ENABLED=1 go build -o ../server.exe ./cmd/server
#
# 环境变量：
#   MOWEN_E2E_BIN    待验证可执行文件（默认仓库根 server.exe）
#   MOWEN_E2E_PORT   测试服务端口（默认 8453）
#   MOWEN_FAKE_PORT  假模型端口（默认 8452，本套件**真的**会打它：PDF 两趟、其余各两趟）
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8453}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8452}"
DATA_DIR="$E2E_RUNDIR/.mowen-resume-tpl-kinds"
WS_DIR="$E2E_RUNDIR/resume-tpl-kinds-ws"

e2e_init "resume_tpl_kinds" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：四份文档各要它出手（PDF 两趟：还原 + 整理两轮；其余各两轮整理）。
e2e_start_fake "$E2E_HERE/fake_llm_resume_kinds.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_resume_kinds.log" || exit 2

# ── 2. 被测服务
# 数据根先清一遍：2026-10-24 模板库落盘改址之后，整理出来的那几份躺在 <数据根>/template/ 里，
# 不再跟着工作目录走。留着上一轮的残留，「上传前库里只有出厂 9 套」那一格假红，
# 而 worker 名字复用还会撞 DUPLICATE_NAME（撞上时整套一条断言都不跑）。
rm -rf "${DATA_DIR:?}"
mkdir -p "$DATA_DIR"
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_resume_tpl_kinds.log" || exit 2

# ── 3. 建 worker：两处必须显式给——
#   · workingDir：产物核对与「工作目录不许长出模板」那两条要一个确定的落点，不给的话套件没法在磁盘上算路径；
#   · imageUrlEnabled:true：PDF 那一趟**必须**走视觉输入，这一格关着时后端是报死而不是静默降级
#     （不带图发一次＝模型凭空编一份 HTML），建 worker 时不给等于整套断言全红且看不出根因。
rm -rf "$WS_DIR"
mkdir -p "$WS_DIR"
WNAME="resume-tpl-kinds"
RAW=$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$E2E_PORT/api/ai/workers" \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"$WNAME\",\"role\":\"assistant\",\"workingDir\":\"$WS_DIR\",\"modelConfig\":{\"provider\":\"openai\",\"model\":\"fake-resume-kinds\",\"baseUrl\":\"http://127.0.0.1:$E2E_FPORT/v1\",\"apiKey\":\"sk-test\",\"thinking\":false,\"maxRetries\":0,\"timeoutMs\":180000,\"temperature\":0.7,\"imageUrlEnabled\":true}}")
WID=$(printf '%s' "$RAW" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.id)}catch(e){console.log('')}})")
if [ -z "$WID" ]; then
  echo "[e2e][FATAL] 创建 worker 失败，原始响应：" >&2
  printf '%.600s\n' "$RAW" >&2
  exit 2
fi
echo "[e2e] worker = $WID  工作目录 = $WS_DIR" >&2

# ── 4. 跑断言
# MOWEN_E2E_ROOT＝数据根（e2e_start_server 在 $dir 下再挂一层 .mowen）：2026-10-24 起
# 模板库不再按员工分家，断言的盘上路径要指全局库那一处，指工作目录会把「改址成功」读成「没落盘」。
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_E2E_WS="$WS_DIR" \
MOWEN_E2E_ROOT="$DATA_DIR/.mowen" \
MOWEN_FAKE_PORT="$E2E_FPORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_resume_tpl_kinds.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "resume_tpl_kinds" "$RC" "$T0"
exit $RC
