#!/usr/bin/env bash
# 验证需求 §8.6.3「会话任务列表显示整条链 + 每一环标着是谁发起的」的 e2e 一键运行器：
#   驱动一次评审闭环（首轮 FAIL → 修订 → 复审 PASS），断言任务列表标发起人 + 子任务缩进。
#
#   1) 启动假模型端点（REVIEW_SCRIPT_chain-reviewer=F1P：首轮 FAIL 才产得出 reviewer 子任务）
#   2) 启动 mowen-go 服务实例
#   3) 运行 verify_tasklist_labels.js 校验 A1–A6
#   4) 回收两个进程
#
# 注意：假模型按 **model 分别** 取剧本（model 名含 "reviewer" 才走评审剧本），
#   且变量名带连字符不是合法 shell 标识符，必须用 env 'K=V' 形式。
#   剧本必须是 F1P（首轮 FAIL）：若首轮即 PASS，就不会有 reviewer 子任务，A1/A3/A5 必然失败。

set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

FAKE_PORT="${FAKE_PORT:-18992}"
PORT="${PORT:-18174}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/tasklist_labels_$(date +%y%m%d_%H%M%S)_$$}"
# 【坑】不要用「固定目录 + rm -rf」清库：safe-delete 会拦截批量删除（>50 文件需按 turn 确认，
# 且 genie-trash 在密集连跑套件时会 "Some operations were aborted" 直接 FAIL_CLOSED），
# 一旦被拦库就没清干净 → 残留员工导致新建同名 409 → 报出一堆看似产品回归的假红。
# 改为每次运行用唯一目录（时间戳 + PID），从根本上不依赖删除。
mkdir -p "$ROOTDIR/ws"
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

free_port "$PORT"
free_port "$FAKE_PORT"


cleanup() {
  [ -n "${FAKE_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$FAKE_PID" /F /T >/dev/null 2>&1
  [ -n "${SRV_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$SRV_PID" /F /T >/dev/null 2>&1
}
trap cleanup EXIT

echo "▶ 启动假模型端点 (REVIEW_SCRIPT_chain-reviewer=F1P) on :$FAKE_PORT"
env PORT="$FAKE_PORT" \
  'REVIEW_SCRIPT_chain-reviewer=F1P' \
  "$NODE_BIN" e2e/fake_llm_server.js >/tmp/tasklist_labels_fake.log 2>&1 &
FAKE_PID=$!

echo "▶ 启动服务实例 on :$PORT（rootDir=$ROOTDIR）"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$PORT" >/tmp/tasklist_labels_srv.log 2>&1 &
SRV_PID=$!

probe() { curl -s -m 4 --noproxy '*' -o /dev/null -w '%{http_code}' "$1" 2>/dev/null; }
echo "▶ 等待服务就绪…"
code=000; fcode=000
for i in $(seq 1 40); do
  code=$(probe "http://127.0.0.1:${PORT}/api/health")
  fcode=$(probe "http://127.0.0.1:${FAKE_PORT}/v1/models")
  if [ "$code" = "200" ] && [ "$fcode" = "200" ]; then break; fi
  sleep 1
done
if [ "$code" != "200" ] || [ "$fcode" != "200" ]; then
  echo "✗ 前置进程未就绪：server=$code fake=$fcode"
  echo "--- server log ---"; tail -20 /tmp/tasklist_labels_srv.log
  echo "--- fake log ---"; tail -20 /tmp/tasklist_labels_fake.log
  exit 1
fi
echo "✓ 前置就绪 (server=$code fake=$fcode)"
# 【坑】连到的服务必须**是本次启动的那个**。端口固定，一旦上一轮的孤儿没清干净，
# 新服务 bind 失败静默退出，这里的探测 curl 会从孤儿拿到 200 —— 于是测试跑在旧库上。
# /api/health 会回自己的 rootDir，用它对暗号：不一致立即失败，别让它悄悄跑完给出假绿/假红。
# 比较时把 \ 与 / 都剥掉再比大小写不敏感，避开 JSON 里反斜杠被转义的差异。
norm_path() { printf '%s' "$1" | tr -d '\\/' | tr 'A-Z' 'a-z'; }
health_root=$(curl -s -m 4 --noproxy '*' "http://127.0.0.1:${PORT}/api/health" \
  | grep -o '"rootDir":"[^"]*"' | head -1 | cut -d'"' -f4)
if [ -n "$health_root" ] && [ "$(norm_path "$health_root")" != "$(norm_path "$ROOTDIR")" ]; then
  echo "x 端口 ${PORT} 上的服务不是本次启动的实例（rootDir=${health_root}，期望 ${ROOTDIR}）"
  echo "  多半是上一轮孤儿进程未清干净：新服务 bind 失败，探测却打到了旧实例上。"
  exit 1
fi
echo "√ 服务身份校验通过（rootDir 与本次一致）"


echo "▶ 运行 e2e：verify_tasklist_labels.js"
PORT="$PORT" FAKE_PORT="$FAKE_PORT" \
  WDIR="${ROOTDIR}/ws" SHOT="${ROOTDIR}/tasklist_labels.png" \
  "$NODE_BIN" e2e/verify_tasklist_labels.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "TASKLIST_LABELS_OK"; else echo "TASKLIST_LABELS_FAIL rc=$rc"; fi
exit $rc
