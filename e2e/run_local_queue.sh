#!/usr/bin/env bash
# 一键验证：本地待发队列 + 插话（真进程 + 真浏览器）。
#
# 守护的硬指标（详见 verify_local_queue.js 头部注释）：
#   1) 任务在跑时点发送 → 浏览器**一个请求都不发**，只在输入框上方多一行
#   2) 「插话」打到真实在飞 run → /chat/interject 200，且这句话落库
#   3) 本轮收尾后排队的消息按序自动推送，并真的进入模型上下文（假模型 /__log 回读）
#   4) 刷新后队列从 localStorage 重建；行内编辑/删除生效；空闲时插话 409 NOT_RUNNING
#   5) 点「停止」后：队列上方那一条「不会自动推送」告警出现，且该轮收尾确实不推送
#      （常态没有说明行，所以这句是「停止后不会自己发」的唯一可见信号，删它 = 吞掉安全提示）
#
# 为什么单独一个假模型（fake_llm_queue.js）：fake_llm.js 的回包是随机 tag，
# 看不出「这一次调用收到了哪句用户话」，而本套件的硬指标 ③ 正是这件事。
#
# 用法：bash e2e/run_local_queue.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8415）
#   MOWEN_FAKE_PORT  假模型端口（默认 8414）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8415}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8414}"
DATA_DIR="$E2E_RUNDIR/.mowen-local-queue"

e2e_init "local_queue" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：SLOW 一轮 ≈ 9s 忙窗口，够脚本入队 + 点插话 + 断言没发包
e2e_start_fake "$E2E_HERE/fake_llm_queue.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_queue.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_local_queue.log" || exit 2

# ── 3. 建 worker
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-queue")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_FAKE_URL="http://127.0.0.1:$E2E_FPORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_local_queue.js" "$WID"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_local_queue.log" 25
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "local_queue" "$RC" "$T0"
exit $RC
