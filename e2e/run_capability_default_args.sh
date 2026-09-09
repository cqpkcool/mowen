#!/usr/bin/env bash
# 能力自检（测试界面）预填 demo 参数 e2e 一键运行器：
#   1) 启动 mowen-go 服务实例（本验证只验证 UI 预填，不实际执行工具，无需假模型端点）
#   2) 运行 verify_capability_default_args.js，断言 create_dirs / create_files 选择时
#      #ctArgs / 表单均已预填示例路径（test_dir/...），用户只需改路径 / 加测试目录。
#   3) 回收服务进程
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

MERGE_PORT="${MERGE_PORT:-18199}"
NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH
SERVER_BIN="${SERVER_BIN:-mowen-go-test.exe}"
ROOTDIR="${ROOTDIR:-D:/tmp/cap_default_$(date +%y%m%d_%H%M%S)_$$}"
mkdir -p "$ROOTDIR" "D:/tmp/cap_default"

free_port() {
  local pids
  pids=$(netstat -ano | awk -v p=":$1" '$4=="LISTENING" && $2 ~ (p "$") {print $5}' | sort -u)
  [ -z "$pids" ] && return 0
  for pid in $pids; do MSYS_NO_PATHCONV=1 taskkill /PID "$pid" /F /T >/dev/null 2>&1; done
  sleep 1
}
free_port "$MERGE_PORT"

cleanup() {
  [ -n "${SRV_PID:-}" ] && MSYS_NO_PATHCONV=1 taskkill /PID "$SRV_PID" /F /T >/dev/null 2>&1
}
trap cleanup EXIT

echo "▶ 启动服务实例 on :$MERGE_PORT"
"./$SERVER_BIN" --rootDir="$ROOTDIR" --port="$MERGE_PORT" >/tmp/cap_default_srv.log 2>&1 &
SRV_PID=$!

probe() { curl -s -m 4 --noproxy '*' -o /dev/null -w '%{http_code}' "$1" 2>/dev/null; }
echo "▶ 等待服务就绪…"
code=000
for i in $(seq 1 40); do
  code=$(probe "http://127.0.0.1:${MERGE_PORT}/api/health")
  [ "$code" = "200" ] && break
  sleep 1
done
if [ "$code" != "200" ]; then
  echo "✗ 服务未就绪：server=$code"
  exit 1
fi
echo "✓ 服务就绪 (server=$code)"

echo "▶ 运行 e2e：verify_capability_default_args.js"
PORT="$MERGE_PORT" "$NODE_BIN" e2e/verify_capability_default_args.js
rc=$?
if [ "$rc" -eq 0 ]; then echo "CAP_DEFAULT_ARGS_OK"; else echo "CAP_DEFAULT_ARGS_FAIL rc=$rc"; fi
exit $rc
