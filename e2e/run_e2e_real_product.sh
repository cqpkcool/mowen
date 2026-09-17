#!/usr/bin/env bash
# run_e2e_real_product.sh —— 用「真实前端产物」跑通 e2erun 脚本化验证管道。
#
# 与 suite 内其他 run_*.sh 不同：本套件不依赖 mowen server 二进制 / 预留端口，
# 自行起静态服务 + 驱动真实 Chrome 跑 spec，因此独立运行、不并入 run_all.sh 默认套件
# （run_all.sh 前置要求编译好的二进制，本套件无此依赖）。
#
# 用法：bash e2e/run_e2e_real_product.sh
# 退出码：0=通过 · 1=断言失败 · 2=环境异常（浏览器运行时缺失等）
set -u
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)"
NODE_BIN="${MOWEN_NODE:-node}"
"$NODE_BIN" "$HERE/verify_e2e_real_product.js"
RC=$?
if [ "$RC" -eq 0 ]; then
  echo "[e2e] e2e_real_product: PASS"
elif [ "$RC" -eq 1 ]; then
  echo "[e2e] e2e_real_product: FAIL (断言失败 / 管道误报)"
else
  echo "[e2e] e2e_real_product: ERROR (环境异常，如浏览器运行时缺失)"
fi
exit "$RC"
