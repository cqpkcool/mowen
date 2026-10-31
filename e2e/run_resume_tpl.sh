#!/usr/bin/env bash
# 一键验证：出厂画布「简历模板助手」（loop 类型 resume-template）在**真进程**里走不走得通——
# 成稿（只读素材）→ 模型调用约束（交一份不合契约的 JSON 必须当场被拦下并重问，合格才落盘）→
# 渲染并导出（工程侧 9 套主题渲出网页简历，再就地转 pdf/docx/pptx 三份真落盘）→ 结束。
#
# 与 run_resume.sh（resume-doc）同一族（真 server + 真磁盘字节），靶子完全不同：
#   那一套证的是「模型手写四份交付物真的落得下来」；这一套证的是「**模型只交数据**，
#   排版与格式转换都由工程侧那两枚节点负责」，其中最硬的一手是约束节点真的把坏 JSON 拦了一次。
#
# 2026-10-21 起另证一件：**六份交付物一律落在同一个子目录里**（工作目录/<主干>/<主干>.{json,-template.html,html,pdf,docx,pptx}），
# 工作目录本层不许散落 resume.* 通用名——分目录是本轮改形的靶子。
# 2026-10-26 改判：那一枚主干**不再跟数据里的姓名走**，由 [约束生成] 让模型按回落链
# （姓名 → 文档名称 → 上传文档的原文件名 → 据内容起一个）在整理成稿这一刻起好，
# 经 <主干>.name.txt 边车递给 [渲染并导出]；取不到只回落、不判失败。
#
# ⚠️ 前置组只认**新** exe：出厂图是 7 节点 / 7 边，既没有已退役的 doc-convert，也没有验收（judge）节点，
#    跑旧 exe 会直接 exit 2（重建方法见下）。
#
# 用法：bash e2e/run_resume_tpl.sh
# ⚠️ 必须先重建一份**新** exe 再指过来（改过 Go 而不重建，跑的就是旧包；
#     旧包没有那三枚节点类型，前置组会直接 exit 2）：
#      cd src && go build -o ../<别的名字>.exe ./cmd/server
#      MOWEN_E2E_BIN=../<别的名字>.exe bash e2e/run_resume_tpl.sh
#
# 环境变量：
#   MOWEN_E2E_BIN    待验证可执行文件（默认仓库根 server.exe）
#   MOWEN_E2E_PORT   测试服务端口（默认 8449）
#   MOWEN_FAKE_PORT  假模型端口（默认 8448）
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8449}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8448}"
DATA_DIR="$E2E_RUNDIR/.mowen-resume-tpl"
WS_DIR="$E2E_RUNDIR/resume-tpl-ws"

e2e_init "resume_tpl" || exit 2
e2e_require_bin || exit 2

# 新鲜度提示（不拦停）：源码比 exe 新 ⇒ 大概率跑的是改动前那份。
if [ -z "${MOWEN_SKIP_FRESHNESS_WARN:-}" ]; then
  NEWER=$(FRESH_EXE="$E2E_BIN" FRESH_ROOT="$E2E_ROOT/src" "$E2E_NODE_BIN" -e 'const fs=require("fs"),p=require("path"),exe=process.env.FRESH_EXE,root=process.env.FRESH_ROOT,out=[];if(fs.existsSync(exe)){const st=fs.statSync(exe).mtimeMs;(function w(d){if(out.length>=3)return;for(const e of fs.readdirSync(d,{withFileTypes:true})){const f=p.join(d,e.name);if(e.isDirectory()){if(e.name!=="tmp"&&e.name!=="dist")w(f);}else if(e.name.endsWith(".go")&&fs.statSync(f).mtimeMs>st)out.push(f);if(out.length>=3)return;}})(root);}console.log(out.join("\n"));' 2>/dev/null)
  if [ -n "$NEWER" ]; then
    echo "[e2e][WARN] 有 .go 文件比待验 exe 更新，先重建再跑（否则测的是旧包）：" >&2
    for f in $NEWER; do echo "[e2e][WARN]   $f" >&2; done
  fi
fi

T0=$(e2e_now)

# ── 1. 假模型
e2e_start_fake "$E2E_HERE/fake_llm_resume_tpl.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_resume_tpl.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_resume_tpl.log" || exit 2

# ── 3. 建 worker：**必须显式给 workingDir**（否则套件没法在磁盘上核对姓名目录里那六份产物）。
mkdir -p "$WS_DIR"
WNAME="resume-tpl"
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
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_E2E_FAKE="http://127.0.0.1:$E2E_FPORT" \
MOWEN_E2E_WS="$WS_DIR" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_resume_tpl.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "resume_tpl" "$RC" "$T0"
exit $RC
