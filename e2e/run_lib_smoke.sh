#!/usr/bin/env bash
# 浏览器自动化基础设施（A/B/C 三档）的常驻烟雾测试聚合器：
#   逐一运行 e2e/lib_*.js 四个自测，验证 A 档视觉快照/软告警 + B 档条件截图/路由
#   拦截 mock + C 档哨兵句柄 在真实 Chromium 下的行为。不依赖 mowen-go 服务。
#
# 前置：系统 Chrome（默认 C:/Program Files/Google/Chrome/Application/chrome.exe）。
# 用法：bash e2e/run_lib_smoke.sh
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe}"
NODE_PATH="${NODE_PATH:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
export NODE_PATH

SMOKES=(
  e2e/lib_visual_smoke.js
  e2e/lib_visual_exit_smoke.js
  e2e/lib_dommock_smoke.js
  e2e/lib_sentinel_smoke.js
)

fail=0
for s in "${SMOKES[@]}"; do
  echo "########## $s ##########"
  "$NODE_BIN" "$s"
  code=$?
  echo "[$([ $code -eq 0 ] && echo PASS || echo FAIL) $s exit=$code]"
  [ $code -eq 0 ] || fail=1
done

# 清理运行时产物（已写入 tmp/，但聚合器兜底清一次）
rm -rf tmp/e2e-visual-selftest tmp/e2e-shot-exitcode 2>/dev/null

echo
if [ $fail -eq 0 ]; then
  echo "=== 全部 lib 烟雾测试通过 ==="
else
  echo "=== 存在失败 ==="
fi
exit $fail
