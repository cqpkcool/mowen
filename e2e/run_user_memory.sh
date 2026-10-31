#!/usr/bin/env bash
# 一键验证：workers.user_memory 那一栏真的进了**发出去的模型请求**（真进程 + 真 SQLite + 真配置文件 + 假模型回读）。
#
# 这一层为什么单独一套件（详见 verify_user_memory.js 头部）：
#   Go 侧 user_memory_test.go 直接调注入函数、worker_user_memory_crud_test.go 验读写，
#   两段各自成立，中间那段（HTTP → DAO → merged 配置 → resolveUserMemory → provider 请求）没有读者。
#   本套件从假模型那一侧回读它到底收到了什么，不看界面、也不看我们自己的日志。
#
# 守护的硬指标（条目与验证脚本同名）：
#   UM1/UM2/UM11 自有值进请求、恰好一块、绝对位置两种形状都对（有系统提示→下标 1；没有→下标 0）
#   UM3     空值员工排的是全局默认那份（四层继承链在运行期走通）
#   UM4     员工级开关关掉只影响该员工（与同批未关的员工成对判）
#   UM5a/b  全局开关关掉 → 无块；恢复 → 有块（缺恢复那一条，「常量假开」也能蒙过关闭那条）
#   UM6     块不写回会话历史（注入是本轮投影，不是落库）
#   UM7     同会话第二轮仍在且逐字相同（常驻，不是只喂首轮）
#   UM8     PUT 换值后下一轮就是新值（worker 缓存确实被失效）
#   UM9     超长记忆裁到 1500 token 预算内并留可见省略标记
#   UM10    清空全局默认后继承者失去、自有值不受影响
#
# 不需要浏览器：这条承诺在 DOM 上看不见；前端那一侧由 static_user_memory_contract_test.go 守。
#
# 用法：bash e2e/run_user_memory.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8481）
#   MOWEN_FAKE_PORT  假模型端口（默认 8480）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端与配置默认值都是编进二进制的：改过 src/ 下任何相关文件后必须先重新构建再跑本套件，
#    否则测的是旧包 —— 判据会假绿（这条对全部套件都成立，本套件尤其明显，因为它判的是注入形状）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8481}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8480}"
DATA_DIR="$E2E_RUNDIR/.mowen-user-memory"

e2e_init "user_memory" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：逐条记录收到的消息（块的位置/条数/原文都从这份记录里读）
e2e_start_fake "$E2E_HERE/fake_llm_memory.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_memory.log" || exit 2

# ── 2. 被测服务（数据根独立：本套件要写全局配置文件，不许碰到开发者的真数据）
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_user_memory.log" || exit 2

# ── 3. 员工与对话全部由验证脚本经 HTTP 驱动：这一栏的取值形状（自有/继承/超长）就是被测对象本身，
#        放在 shell 里建会把「创建请求长什么样」这一环挪出判据。
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_FAKE_URL="http://127.0.0.1:$E2E_FPORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_user_memory.js"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_user_memory.log" 25
  echo "[e2e] 附假模型收到的请求（截断）："
  curl -s -m 3 --noproxy '*' "http://127.0.0.1:$E2E_FPORT/__log" | head -c 1200
  echo
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "user_memory" "$RC" "$T0"
exit $RC
