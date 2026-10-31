#!/usr/bin/env bash
# 附件 PDF 内联链验收（2026-10-22 改为「上传即内联」，与 omlx「附加文档」一致）：
# 上传 PDF → 回执**带正文**（docproc 提取的 Markdown，无 convertible 引用）→ 提交 →
# **模型请求里是带行号前缀的内联正文块（<file_contents>），模型直接读到 PDF 内容**。
#
# 为什么整条链量到这里：旧 function-calling 方案只把 PDF 当「引用」交给模型，模型手上没有能读
# 到正文的路，表现成 doc_read 失败、答「无法读取这份 PDF」。本套件量的是端到端——
# 上传取正文 → tasks 落库 → 折进请求 → 假模型亲手收到的请求体能看到正文（见
# verify_attachment_pdf.js 判据 15/16/17）。
#
# 上传侧只做本地文本层提取，正文随附件内联进提示词；pdf_to_markdown 工具仅保留给
# 工作区路径 PDF 或由模型按 attachment_id 主动重读（判据仍在 src/internal/tool/impl/pdf_to_markdown_test.go）。
#
# 用法：bash e2e/run_attachment_pdf.sh
# ⚠️ 后端改动：本套件量的是 Go 侧与 HTTP，但服务是 go:embed 的二进制，改过 static/ 也要重建。
#      MOWEN_E2E_BIN=../tmp/server_x.exe bash e2e/run_attachment_pdf.sh
#
# 环境变量：
#   MOWEN_E2E_BIN    待验证可执行文件（默认仓库根 server.exe）
#   MOWEN_E2E_PORT   被测服务端口（默认 8625）
#   MOWEN_FAKE_PORT  假模型端口（默认 8624）
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8625}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8624}"
DATA_DIR="$E2E_RUNDIR/.mowen-attachment-pdf"
WS_DIR="$E2E_RUNDIR/attachment-pdf-ws"
REC_FILE="$E2E_RUNDIR/rec_llm_attachment_pdf.json"

e2e_init "attachment_pdf" || exit 2
e2e_require_bin || exit 2

# 兜底闸门（与上传内联路径无关，仅防误触发 pdf_to_markdown 工具去解析全局默认模型）：
# 本套件验收的是「上传即内联」，上传侧已不调用工具；此处只是 belt-and-suspenders，
# 避免全新数据根把全局默认种子成内网模型后被任何遗漏路径敲到。
export MOWEN_PDF_MD_LLM=0

T0=$(e2e_now)

rm -rf "$DATA_DIR" "$WS_DIR"
mkdir -p "$WS_DIR"
rm -f "$REC_FILE"*

# 记录式假模型：它把请求体原文落盘，判据就是「那里面有没有 PDF 正文」
"$E2E_NODE_BIN" "$E2E_HERE/fake_llm_record.js" "$E2E_FPORT" "$REC_FILE" &
e2e_register "$!" "$E2E_FPORT"
e2e_sleep_ms 800

e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_attachment_pdf.log" || exit 2

echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_E2E_WS="$WS_DIR" \
MOWEN_E2E_TMP="$E2E_RUNDIR" \
MOWEN_REC_FILE="$REC_FILE" \
MOWEN_REC_PORT="$E2E_FPORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_attachment_pdf.js"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "attachment_pdf" "$RC" "$T0"
exit $RC
