#!/usr/bin/env bash
# 一键验证：agent 用工具写了文件之后，dock「文件」那一列自己追平（用户 2026-10-26 报的缺陷）。
#
# 守护的硬指标（逐条对应 verify_file_tree_refresh.js）：
#   1) 面板开着跑一轮：write_file 落盘后树里自己长出那一行（一次手动动作都不做），
#      且它出现在**本轮收尾之前** —— 否则「工具结束时刷」与「轮次结束时顺手刷」分不开
#   2) 同一轮里 run_terminal_cmd 用 shell 重定向写的那枚也自己长出来
#      —— 钉的是「刷新**不按工具名过滤**」：只发 write_file 的话，前端复制一份按名字判的名单照样全绿
#   3) 自动刷新不许把用户展开过的那层收回去（懒拉与「只重拉展开过的层」两条口径不变）
#   4) 慢轮整轮里 /files 的 GET 次数有上界（没被绕过成每帧每 token 刷一趟）
#   5) 快轮（两次工具收尾挤进同一个合并窗）只刷一趟 —— 慢轮那格量不出「合并」这件事
#   6) 面板收起着跑一整轮：零条 /files 请求；重新展开后那枚文件立刻在（后一条给前一条当前提自证）
#   7) 刷新失败那一趟把原来的树原样放回去（不清空成空列表）
#   8) 零 console.error / 零未捕获异常（掐请求那段里探针自己造的 ERR_FAILED 除外，单列一格看）
#
# 为什么单独一个假模型（fake_llm_file_refresh.js）：要的是「两条互不相干的写盘路各来一次」
# +「一轮里两次收尾挤进同一个合并窗」+「一轮只写一枚」，最后那轮只写一枚，好让「收起时不刷」
# 那格的期望值是零而不是「得先算清该刷几趟」。
#
# 用法：bash e2e/run_file_tree_refresh.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8463）
#   MOWEN_FAKE_PORT  假模型端口（默认 8462）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）⚠️ 本脚本不 go build
#   NODE_BIN / NODE_MODULES  managed node 与模块目录
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/split/ 下任何文件后必须先重新构建再跑本套件。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8463}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8462}"
DATA_DIR="$E2E_RUNDIR/.mowen-file-tree-refresh"
WS_DIR="$E2E_RUNDIR/file-tree-refresh-ws"

e2e_init "file_tree_refresh" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：R1 两枚写盘（write_file + shell 重定向）、R2 一枚，全程真 SSE 分片
e2e_start_fake "$E2E_HERE/fake_llm_file_refresh.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_file_refresh.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_file_tree_refresh.log" || exit 2

# ── 3. 工作目录夹具：两枚旧东西（一目录一文件），探针三枚由工具在跑出来。
#      每次重建；数据根是复用的，固定 worker 名会在第二轮撞 DUPLICATE_NAME（表现是整格 ERROR）。
rm -rf "$WS_DIR"
mkdir -p "$WS_DIR/notes"
printf 'inner fixture\n' > "$WS_DIR/notes/inner.txt"
printf 'old fixture\n' > "$WS_DIR/note.txt"
WNAME="ftr-$$-$RANDOM"
# JSON 里全是 ASCII：Git Bash 会给原生 exe 的命令行参数按 GBK 重编码，中文进 -d 必坏。
RAW=$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$E2E_PORT/api/ai/workers" \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"$WNAME\",\"role\":\"assistant\",\"workingDir\":\"$WS_DIR\",\"modelConfig\":{\"provider\":\"openai\",\"model\":\"fake-1\",\"baseUrl\":\"http://127.0.0.1:$E2E_FPORT/v1\",\"apiKey\":\"sk-test\",\"thinking\":false,\"maxRetries\":0,\"timeoutMs\":120000,\"temperature\":0.7}}")
WID=$(printf '%s' "$RAW" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.id)}catch(e){console.log('')}})")
if [ -z "$WID" ]; then
  echo "[e2e][FATAL] 创建 worker 失败，原始响应：" >&2
  printf '%.600s\n' "$RAW" >&2
  exit 2
fi
echo "[e2e] worker = $WID  工作目录 = $WS_DIR" >&2

# ── 4. 跑断言
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_file_tree_refresh.js" "$WID"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_file_tree_refresh.log" 20
  echo "[e2e] 附假模型剧本："
  curl -s -m 3 --noproxy '*' "http://127.0.0.1:$E2E_FPORT/__log" | head -c 800
  echo
  echo "[e2e] 附工作目录实际落盘："
  ls -1 "$WS_DIR" 2>/dev/null | tr '\n' ' '
  echo
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "file_tree_refresh" "$RC" "$T0"
exit $RC
