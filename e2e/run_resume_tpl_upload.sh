#!/usr/bin/env bash
# 一键验证：节点弹窗里那栏「模板」（简历模板库）在真浏览器 + 真服务 + 真模型替身 + 真磁盘上是完整一条闭环——
# 列内置 9 套 → 传一份 HTML **文档**（交后台 agent 整理：不合格的那一份被回贴、第二轮才交对）
# → 盘上同时落 `<id>.html` 与配套数据 `<id>.json` → 传完即选中、整理出来的那份 JSON 灌进数据格
# → 预览渲的就是刚整理那一份 → 保存后 workConfig.theme 就是它 → 重开认的还是库里那份
# → 删除后盘上那一对随之消失、格子被改成不悬空的那个 id。
# 第二份上传走的是另一档：传一份**成品文档**（没有任何模板引用），落盘的必须是模型整理出来的模板，
# 而不是那份原文——这一条只有真 HTTP 才能证（handler 那边是替身模型）。
#
# 与 run_resume_tpl.sh 的分工：那一套量的是**执行期**（坏 JSON 被约束节点当场拦下、三种交付件真落盘）；
# 这一套量的是**编辑期**（面板与那一格是不是同一本账，以及那颗上传钮背后的 agent 循环）。
# Go 侧的跨语言围栏只查得到键名与接线，查不到「上传落到了进程 cwd」「整理环节没生效、原文被原样落盘」
# 「选完不写格子」「删掉选中行留下悬空 id」这四件只有真进程才暴露的事。
#
# 用法：bash e2e/run_resume_tpl_upload.sh
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件（假通过）。
#      cd src && go build -o ../tmp/server_tpl.exe ./cmd/server
#      MOWEN_E2E_BIN=../tmp/server_tpl.exe bash e2e/run_resume_tpl_upload.sh
#
# 环境变量：
#   MOWEN_E2E_BIN    待验证可执行文件（默认仓库根 server.exe）
#   MOWEN_E2E_PORT   测试服务端口（默认 8451）
#   MOWEN_FAKE_PORT  假模型端口（默认 8450，本套件**真的**会打它：两次上传各两跳）
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8451}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8450}"
DATA_DIR="$E2E_RUNDIR/.mowen-resume-tpl-upload"
WS_DIR="$E2E_RUNDIR/resume-tpl-upload-ws"

e2e_init "resume_tpl_upload" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：这一套现在必须有真答复——上传那颗钮走的是同步的 agent 整理循环，
#       拿不到工具调用就是 400「整理模板失败」，盘上一个文件都不落（用户裁定的「一律报死，什么都不存」）。
e2e_start_fake "$E2E_HERE/fake_llm_resume_import.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_resume_tpl_upload.log" || exit 2

# ── 2. 被测服务
# 数据根先清一遍：2026-10-24 模板库落盘改址之后，用户上传的那几份躺在 <数据根>/template/ 里，
# 不再跟着工作目录走（下面 rm 掉的 $WS_DIR 里已经没有它们了）。留着上一轮的残留，
# 「上传前库里只有出厂 9 套」那一格就假红，而 worker 名字复用还会撞 DUPLICATE_NAME。
rm -rf "${DATA_DIR:?}"
mkdir -p "$DATA_DIR"
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_resume_tpl_upload.log" || exit 2

# ── 3. 建 worker：**必须显式给 workingDir**——上传的那份模板就落在这儿，
#       不给的话套件没法在磁盘上核对「落的是工作目录而不是进程 cwd」这一手。
rm -rf "$WS_DIR"
mkdir -p "$WS_DIR"
WNAME="resume-tpl-upload"
RAW=$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$E2E_PORT/api/ai/workers" \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"$WNAME\",\"role\":\"assistant\",\"workingDir\":\"$WS_DIR\",\"modelConfig\":{\"provider\":\"openai\",\"model\":\"fake-resume-tpl\",\"baseUrl\":\"http://127.0.0.1:$E2E_FPORT/v1\",\"apiKey\":\"sk-test\",\"thinking\":false,\"maxRetries\":0,\"timeoutMs\":180000,\"temperature\":0.7}}")
WID=$(printf '%s' "$RAW" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.id)}catch(e){console.log('')}})")
if [ -z "$WID" ]; then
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
# MOWEN_E2E_ROOT＝数据根：e2e_start_server 实际递出去的那个（它在 $dir 下再挂一层 .mowen）。
# 模板库断言按它算盘上路径，少这一层会把「改址成功」读成「盘上什么都没有」。
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_E2E_WS="$WS_DIR" \
MOWEN_E2E_ROOT="$DATA_DIR/.mowen" \
MOWEN_FAKE_PORT="$E2E_FPORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_resume_tpl_upload.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "resume_tpl_upload" "$RC" "$T0"
exit $RC
