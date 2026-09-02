#!/usr/bin/env bash
# 「评审嵌 worker agent loop 的串行阶段式闭环」e2e 一键运行器：
#   1) 启动假模型端点（按评审员 model 分别下发剧本）
#   2) 启动 mowen-go 服务实例（干净临时库）
#   3) 运行 verify_serial_review.js 驱动闭环并断言
#   4) 回收两个进程
#
# 剧本矩阵（与 verify_serial_review.js 的场景一一对应）：
#   reviewer-A  F1P  甲：首轮 FAIL、复审 PASS      （场景 1 串行 + 内部续改）
#   reviewer-B  P    乙：直接 PASS
#   reviewer-C  FF   丙：始终 FAIL                  （场景 2 改到上限 → exhausted）
#   reviewer-D  P    丁：直接 PASS
#   reviewer-E  FF   戊：始终 FAIL                  （场景 3 gate 已废：1 FAIL 即 exhausted）
#   reviewer-F  P    己：直接 PASS
#   reviewer-G  P    庚：直接 PASS
#   reviewer-H  ERR  辛：调用返 500                （场景 4 调用失败红线）
#
# 用法：bash e2e/run_serial_review.sh

set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

FAKE_PORT="${FAKE_PORT:-18093}"
MERGE_PORT="${MERGE_PORT:-18141}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/serial_rev_$(date +%y%m%d_%H%M%S)_$$}"
# 【坑】不要用「固定目录 + rm -rf」清库：safe-delete 会拦截批量删除（>50 文件需按 turn 确认，
# 且 genie-trash 在密集连跑套件时会 "Some operations were aborted" 直接 FAIL_CLOSED），
# 一旦被拦库就没清干净 → 残留员工导致新建同名 409 → 报出一堆看似产品回归的假红。
# 改为每次运行用唯一目录（时间戳 + PID），从根本上不依赖删除。
mkdir -p "$ROOTDIR" "$ROOTDIR/ws"
# ---------------------------------------------------------------------------
# 【坑·根因】Git Bash 下 `taskkill //PID X //F //T` 是**无效写法**，taskkill 会直接报
#   「错误: 无效参数/选项 - '//PID'」—— 也就是说 cleanup 从来没真正杀掉过子进程，
#   固定端口上会不断累积孤儿监听进程。新服务随后 bind 失败静默退出，但就绪探测 curl
#   仍能从孤儿拿到 200，于是测试跑在**上一轮的旧库**上，表现为员工重名 409、
#   评审从来不跑、反馈为空等一整片「假红」，极难定位。
# 唯一在本环境生效的写法是：MSYS_NO_PATHCONV=1 taskkill /PID <pid> /F /T
# ---------------------------------------------------------------------------
free_port() {
  local pids
  pids=$(netstat -ano | awk -v p=":$1" '$4=="LISTENING" && $2 ~ (p "$") {print $5}' | sort -u)
  [ -z "$pids" ] && return 0
  echo "  ! 端口 $1 上有残留监听，清理: $(echo $pids | tr '\n' ' ')"
  for pid in $pids; do MSYS_NO_PATHCONV=1 taskkill /PID "$pid" /F /T >/dev/null 2>&1; done
  sleep 1
}

free_port "$MERGE_PORT"
free_port "$FAKE_PORT"


cleanup() {
  [ -n "${FAKE_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$FAKE_PID" /F /T >/dev/null 2>&1
  [ -n "${SRV_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$SRV_PID" /F /T >/dev/null 2>&1
}
trap cleanup EXIT

echo "▶ 启动假模型端点（按评审员分别下发剧本）on :$FAKE_PORT"
# 注意：变量名带连字符不是合法 shell 标识符，必须用 env 'K=V' 形式传入，不能写 `K=V cmd` 前缀。
env PORT="$FAKE_PORT" \
  'REVIEW_SCRIPT_reviewer-A=F1P' \
  'REVIEW_SCRIPT_reviewer-B=P' \
  'REVIEW_SCRIPT_reviewer-C=FF' \
  'REVIEW_SCRIPT_reviewer-D=P' \
  'REVIEW_SCRIPT_reviewer-E=FF' \
  'REVIEW_SCRIPT_reviewer-F=P' \
  'REVIEW_SCRIPT_reviewer-G=P' \
  'REVIEW_SCRIPT_reviewer-H=ERR' \
  "$NODE_BIN" e2e/fake_llm_server.js >/tmp/serial_rev_fake.log 2>&1 &
FAKE_PID=$!

echo "▶ 启动服务实例 on :$MERGE_PORT（rootDir=$ROOTDIR）"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$MERGE_PORT" >/tmp/serial_rev_srv.log 2>&1 &
SRV_PID=$!

probe() { curl -s -m 4 --noproxy '*' -o /dev/null -w '%{http_code}' "$1" 2>/dev/null; }
echo "▶ 等待服务就绪…"
code=000; fcode=000
for i in $(seq 1 40); do
  code=$(probe "http://127.0.0.1:${MERGE_PORT}/api/health")
  fcode=$(probe "http://127.0.0.1:${FAKE_PORT}/v1/models")
  if [ "$code" = "200" ] && [ "$fcode" = "200" ]; then break; fi
  sleep 1
done
if [ "$code" != "200" ] || [ "$fcode" != "200" ]; then
  echo "✗ 前置进程未就绪：server=$code fake=$fcode"; echo "--- server log ---"; tail -20 /tmp/serial_rev_srv.log; echo "--- fake log ---"; tail -20 /tmp/serial_rev_fake.log; exit 1
fi
echo "✓ 前置就绪 (server=$code fake=$fcode)"
# 【坑】连到的服务必须**是本次启动的那个**。端口固定，一旦上一轮的孤儿没清干净，
# 新服务 bind 失败静默退出，这里的探测 curl 会从孤儿拿到 200 —— 于是测试跑在旧库上。
# /api/health 会回自己的 rootDir，用它对暗号：不一致立即失败，别让它悄悄跑完给出假绿/假红。
# 比较时把 \ 与 / 都剥掉再比大小写不敏感，避开 JSON 里反斜杠被转义的差异。
norm_path() { printf '%s' "$1" | tr -d '\\/' | tr 'A-Z' 'a-z'; }
health_root=$(curl -s -m 4 --noproxy '*' "http://127.0.0.1:${MERGE_PORT}/api/health" \
  | grep -o '"rootDir":"[^"]*"' | head -1 | cut -d'"' -f4)
if [ -n "$health_root" ] && [ "$(norm_path "$health_root")" != "$(norm_path "$ROOTDIR")" ]; then
  echo "x 端口 ${MERGE_PORT} 上的服务不是本次启动的实例（rootDir=${health_root}，期望 ${ROOTDIR}）"
  echo "  多半是上一轮孤儿进程未清干净：新服务 bind 失败，探测却打到了旧实例上。"
  exit 1
fi
echo "√ 服务身份校验通过（rootDir 与本次一致）"


echo "▶ 运行 e2e：verify_serial_review.js"
BASE="http://127.0.0.1:${MERGE_PORT}" \
FAKE="http://127.0.0.1:${FAKE_PORT}" \
DB="${ROOTDIR}/worker.db" \
"$NODE_BIN" e2e/verify_serial_review.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "SERIAL_REVIEW_OK"; else echo "SERIAL_REVIEW_FAIL rc=$rc"; fi
exit $rc
