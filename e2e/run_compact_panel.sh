#!/usr/bin/env bash
# 一键验证：调 LLM 节点上的「上下文压缩」入口（单击卡片左侧节点图标 → 直达配置 Tab 的压缩段
# → 六项参数渲染 → 覆写落库 → 回显 → 撤销覆写 → 整类覆盖）。
#
# 入口形状经过两改，本套件按第二改（2026-09-24 改判）重钉：
#   ① 撤掉独立压缩节点，压缩并入「调 LLM 的节点」；
#   ② 入口从「卡片左下角 .rf-ccompact 芯片 + 双击」换成「节点图标 .rf-cicon-cfg + 单击」，
#      覆盖面从 model 一类扩到 7 类调 LLM 的节点。
#
# 守护的硬指标（详见 verify_compact_panel.js 头部注释）：
#   1) 真 DOM 里 .rf-ccompact 计数为 0（复活 = 两个入口而分派只认图标）；每张卡片恰一颗图标、
#      入口类只挂一处，且悬停标题带压缩读数与「单击图标配置本节点」
#   2) 入口收得到事件（.rf-cbody 整块 pointer-events:none，靠 .rf-cnode .rf-cicon 开回来）；
#      真单击直达「配置」Tab
#   3) 六项参数逐项渲染，量程/步长/占位符「留空 = 全局 X」等于后端真实默认值
#   4) 一个都不填 → 落库一个压缩键都没有；填两项 → 恰好多出那两项（留空绝不发 0，发 0 等于关掉护栏）；
#      模式改回 auto → compressMode 键也要消失
#   5) 单击图标能回显已存覆写；清空一个框 = 撤销该覆写而不是写 0
#   6) 整类覆盖：judge（名单内新宿主）有入口、repl（有配置页无压缩段）没入口，
#      再对全画布卡片做「有入口 ⟺ 类型在 7 类名单里」双向核对
#
# 用法：bash e2e/run_compact_panel.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8407）
#   MOWEN_FAKE_PORT  假模型端口（默认 8406）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件，
#    否则测的是旧页面（假通过）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8407}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8406}"
DATA_DIR="$E2E_RUNDIR/.mowen-compact-panel"

e2e_init "compact_panel" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：本套件不跑真实压缩（detect 零副作用、也不调模型），只需要模型端点存在
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_compact.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_compact_panel.log" || exit 2

# ── 3. 建 worker（默认画布自带 start/model/end，够校验通过；被反复改写的那个 model 节点由拖拽现建）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-compact")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_compact_panel.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "compact_panel" "$RC" "$T0"
exit $RC
