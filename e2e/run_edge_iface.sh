#!/usr/bin/env bash
# 一键验证：画布连线按「输入/输出接口」判兼容，不兼容的接不上，且页签说的与实际拦的是同一句话。
#
# 守护的硬指标（逐条缘由见 verify_edge_iface.js 头部注释）：
#   1) GET .../agentloop/node-interfaces 的矩阵行列覆盖全部已登记类型、每格 {ok:布尔}，
#      被拒的格带理由、放行的格不带，且**确有被拒的格子**（整表放行 ⇒ 其余各条一起假绿）
#   2) 清单里的 label 与画布卡片自己渲染出的徽标逐字相同（页签 / 拒绝理由 / 卡片同一称呼）
#   3) 节点弹窗的「接口」页签：画布上每一类都点得开，表行数、「必需」标记数、上下游芯片数
#      与服务端声明逐格对齐；空表显式说「没有」
#   4) 画布上每一对不兼容组合各真拖一次：悬停端口 .rf-hot-err + 临时线 .rf-err、
#      松手 toast 逐字等于矩阵那一格、POST /edges 一次都不发、连线数不变
#   5) 把连线拖到空白处 ⇒ 侧栏名单里 .rf-cpal-off 恰好等于矩阵被拒的那些格；点灰条目被拒、
#      不建节点、面板不关
#   6) 正向对照：一对兼容且尚未相连的节点拖得起来（端口描绿 + POST 发出 + 连线落库），随后删回
#      （没有这一格，第 4 项的「连线数不变」可能只是「连线彻底坏了」）
#   7) 存量不兼容连线（把工具节点类型改成「开始」造出来）只被列出、不被自动删；那句理由与矩阵
#      逐字相同；类型改回后提示消失
#   8) 断供兜底（新页面导航前拦掉 node-interfaces）：页签画告警条而不是空表，此时不兼容的线
#      仍被后端 createEdge 用同一段 dao 拒掉
#
# 变异验证（台账 scratch/ifacee2emut/run_e2e.py：每格「下毒→重新构建→跑整本→内存还原→sha1 复核」，
# 五格 2026-10-17 实测，账面见该目录 ledger_machine.md；每格都跑满 25 条判决，下限闸防中途断）：
#   E1 validateEdge 的查表摘掉（改成常量 {ok:true}）⇒ 2 条红：
#      「每一对被拒组合…」＋「主页面全程无 pageerror/console.error」
#      （后者是同一件事的另一半：前端不拦 ⇒ 请求真发出去 ⇒ 后端 400 在 console 里留一发，
#       正是这条判据要区分开的「前端拦」与「后端回滚」）；
#   E2 侧栏存量扫描的查表摘掉 ⇒ 2 条红：「存量不兼容连线被侧栏点名」＋那句理由的逐字比对；
#   E3 空表那句「没有」的说明摘掉 ⇒ 1 条红：「画布上每一类节点都有『接口』页签…」；
#   E4 后端兜底把方向问反（EdgeVerdictOf(tn,fn)）⇒ 3 条红：「断供时不兼容的线仍被拒」
#      ＋正向对照那格（反着问会把 start 那条「不能有入边」算到合法线上）＋ console 那格；
#   C1 等价对照：只把灰条目透明度 .38→.5 ⇒ 25 条全绿（视觉旋钮不该被这套判据咬住）。
#   一条界外：alRenderNodeIface 的「到货后补画」这一刀在本套件**抓不到**（画布打开时就去拉清单，
#   等弹窗开合早到货了），它归 Go 侧静态围栏 src/internal/web/static_node_iface_fence_test.go（7 条）
#   与台账 scratch/ifacemut/run_all.py（37 格，T4/T5 就是这两行）管。
#
# 用法：bash e2e/run_edge_iface.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8631）
#   MOWEN_FAKE_PORT  假模型端口（默认 8630）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件，
#    否则测的是旧页面（假通过）。E2E_BIN 在 source lib/harness.sh 那一刻就定死，
#    所以要指 scratch 那份新构建的话，必须在 source 之前导出（详见 lib/harness.sh 顶部注释）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8631}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8630}"
DATA_DIR="$E2E_RUNDIR/.mowen-edge-iface"

e2e_init "edge_iface" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：本套件一个节点都不跑，起它只为与其它画布套件同一套端口隔离口径
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_edge_iface.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_edge_iface.log" || exit 2

# ── 3. 建 worker（拿到出厂默认画布：start/model/branch/tools/end 五种类型，
#        「开始→工具」「开始→结束」「结束→任何一枚」都在矩阵里被拒，正是拖拽那一条要真拦的东西）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-edgeiface")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_edge_iface.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "edge_iface" "$RC" "$T0"
exit $RC
