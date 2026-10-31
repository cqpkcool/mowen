#!/usr/bin/env bash
# 一键验证：「维护弹窗」族（角色预设维护 / 模型配置值表）的可见性与形状契约。
#
# 守护的硬指标（详见 verify_maint_tables.js 头部注释）：
#   1) 工具分组全部展开后：逐条 .cap-item 高 ≥40px、不越出所属 .cap-group 矩形，
#      且容器 scrollHeight > clientHeight（防止"把分组压扁到装得下"这种假通过）
#   2) 组头 ✓N 随勾选双向变化，并与底部「已勾 N 个」同步
#   3) 「+ 新建配置」按钮单行不折行（nowrap + flex-shrink:0）
#   4) 三张窗体（角色预设维护 / 模型配置值表 / 全局默认配置）都换成 Qdrant 面板那一种覆盖区：
#      「顶栏以下、图标条右侧」那一整块（顶边与 .layout 齐平）。逐边对着现量的参照物
#      （.tool-strip 右缘与 .layout 其余三边），卡片外壳（圆角/阴影）为 0，关闭钮里那枚 svg 有尺寸
#      —— 判据是 T4a~T4e，参照物一律现量，套件里不写 42 这个数（写了就成了图标条宽度的第二份出处）
#   5) 六列按 CSS 声明的占比定长分配（±4pp），不再由 Base URL 吞掉剩余空间
#   6) 全程不点保存：结束后预设列表那一格与开场逐字相同
#   7) 模型配置值表的新建/编辑：叠在值表之上的弹式窗体（卡片四边留白 + 有圆角），保存/取消住在
#      卡片自己的 foot 里，无 key 小字行；值表本体不再有 modal-foot，取消/收窗都不关值表那张
#   8) 全局默认配置 → 能力 那张工具列表铺满覆盖区（2026-10-12 用户裁定「不要留那么多空位置」）：
#      列表底边到右栏底边之间只剩现量的那几层内距（面板内缩 + 行距 + 底部错误提示行）。两份夹具
#      各钉一半——内容满时（T11a~c）与过滤到零命中、盒里有 446px 剩余空间时（T11d~e）；只有后者
#      才看得见三环 flex-grow（内容超出时 shrink-to-fit 与 grow-to-fill 量出来是同一个盒子）。
#      变异台账 scratch/capspacemut/run_all.sh 八轮（六抓 + 一份原始 + 一份只改注释的对照）
#   8) 两张居中表单窗（#modalModelForm / #modalModel）的**正文**四边对卡片外壳都留白 ≥8px
#      （T9e/T9f）—— 第 7 条那句「卡片四边留白」量的是卡片对覆盖区，量不到内容有没有内距
#   9) 确认框/输入框的层叠天花板（T13a~T13f，2026-10-28 用户截图报「删除功能不起作用」）：
#      值表里点「删除」要真出框、卡片中点与「确定」中点都回问到自己（elementFromPoint）、真鼠标点得到
#      取消、Esc 只收这一张且不留幽灵遮罩、点确定整条链发出 DELETE 并让那一行消失，另两档宿主（123/121）
#      里同一把尺子也显形。判据一律走命中测试，rect 与 clientHeight 量不到遮挡。
#  10) 全局默认配置 →「图像与 OCR」页的「工具测试…」入口（T14a~d，2026-10-29）：与「OCR 引擎」
#      标签同一行、在标签右缘之后，点击命中回问到自己；点开的是 #capabilityTestModal（列表真渲染），
#      关掉后配置页仍在、OCR 页签还开着。静态那一半在 static_ocr_tool_test_entry_fence_test.go。
#
# 用法：bash e2e/run_maint_tables.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8469）
#   MOWEN_FAKE_PORT  假模型端口（默认 8468）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件，
#    否则测的是旧页面（假通过）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8469}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8468}"
DATA_DIR="$E2E_RUNDIR/.mowen-maint-tables"

e2e_init "maint_tables" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：本套件不生成任何东西，起它只为与其它套件同一套端口隔离口径
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_maint_tables.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_maint_tables.log" || exit 2

# ── 3. 建 worker（弹窗族挂在顶栏菜单上，需要一个已选中的 worker 才能进应用）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-mainttables")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_maint_tables.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "maint_tables" "$RC" "$T0"
exit $RC
