#!/usr/bin/env bash
# 验证：工作流面板【无任值守的画布】—— CRUD + 启停 + 立即运行 + 执行记录 + 删除 主链路。
#
# 守护的硬指标（对应从定时任务面板泛化的「通用画布」同构实现）：
#   1) 更多菜单有「工作流」入口
#   2) 打开面板：空状态（#wfEmpty 可见、#wfEdit 隐藏、列表「还没有工作流」）
#   3) 新建默认值就位；走 UI 建工作流（填 name → 从右侧节点面板加 开始+模型思考+结束 → 保存）
#      → 落库生效，GET 详情画布含 wf_start + wf_model + wf_end 节点
#   4) 启停护栏：取消启用保存 → GET enabled=false；再启用保存 → enabled=true
#   5) 立即运行 → GET runs 至少一条、triggerReason=manual；面板渲染运行记录表
#   6) 删除 → GET 列表不再含该工作流；面板回到空状态
#   7) console.error = 0、pageerror = 0
#   8) 第 31 轮 N-16：生成进行中杀掉进程 → 同一份数据目录重启，那一行自己收成「失败」
#      并点名病因（库里 failed／摘要不再说「还在生成」／角标「失败」／菜单给「重新生成」退路，
#      都在真页面上量，细节见 e2e/verify_workflow_restart.js）
#
# 真正的周期触发由后端 workflow.Scheduler 在进程内定时扫描，不在本套件覆盖。
#
# 用法：bash e2e/run_workflow.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8359）
#   MOWEN_FAKE_PORT  假模型端口（默认 8358）
#   MOWEN_E2E_BOARD_PORT  假看板端口（默认 8360，第 15 轮招聘源那一支）
#   MOWEN_FAKE_BROWSER_LLM_PORT 发 browser_* 工具调用的假模型端口（默认 8361，第 17 节那一支）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh" 2>/dev/null \
  || source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8359}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8358}"
E2E_BPORT="${MOWEN_E2E_BOARD_PORT:-8360}"
# 第 18 轮 Q-6 那一支专用的假模型（发 browser_* 工具调用的那一份），与上面两个互不相干。
E2E_SBPORT="${MOWEN_FAKE_BROWSER_LLM_PORT:-8361}"
DATA_DIR="$E2E_RUNDIR/.mowen-workflow"

e2e_init "workflow" || exit 2
e2e_require_bin || exit 2

T0=$(date +%s)

# ── 1. 假模型（建 worker 需要合法 modelConfig；工作流逻辑本身不依赖模型）
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_workflow.log" 200 4 || exit 2

# 假看板：第 15 轮「招聘源」那一支的外部依赖（Greenhouse 形状的 /jobs，另有一条 /dead/jobs 回 404）。
# 抓取器拼的是 base_url + "/jobs?content=true"，所以基址只给到根，路径由产品代码自己拼——这也就顺手钉住了那个拼法。
e2e_start_fake "$E2E_HERE/fake_board.js" "$E2E_BPORT" "$E2E_RUNDIR/fake_board.log" || exit 2

# 第 18 轮 Q-6：「右击输出接口 → 生成工作流」那一路要的假模型。它发的是真 browser_* 工具调用，
# 由常驻 Chrome（tool/nuphus）在假看板那张申请表单上把投递真的走一遍，收尾交出一份 JSON 数组。
# 假站基址递给它是为了剧本里的 url 与画布上录入的入口网址逐字相等（回放比的就是这一串）。
# 简历只有一枚名字：剧本（假模型）与夹具（verify 写进员工工作目录的那份）必须同一个字，
# 所以走环境变量递过去，免得两处各抄一份、改一处就悄悄对不上。
export MOWEN_FAKE_BOARD_BASE="http://127.0.0.1:$E2E_BPORT"
RESUME_NAME="resume-e2e.txt"
export MOWEN_FAKE_RESUME_NAME="$RESUME_NAME"
e2e_start_fake "$E2E_HERE/fake_llm_browser.js" "$E2E_SBPORT" "$E2E_RUNDIR/fake_llm_browser.log" || exit 2

# ── 2. 被测服务（启动即空列表：wipe 上次运行遗留的 .mowen 数据，确保不残留旧版播种的内置工作流）
rm -rf "$DATA_DIR"
# 投递引擎那一支（第 17 轮 P-3）：三样缺一样，「通过并投递」就只能停在 needs_human。
#   · MOWEN_APPLYPILOT_BROWSER=playwright：换掉 factory.go 的缺省 UnavailableBrowser。那是安全默认
#     （口径②：不装引擎就绝不假装投出去），所以只有显式打开才允许真投递；
#   · NODE_PATH：驱动脚本是 `node <临时文件>`，require 只按这一份找（本机装的是 playwright-core）；
#   · MOWEN_CHROME：playwright-core 不自带浏览器，脚本按这一枚递 executablePath。
#     路径现算自 harness.js 的 resolveChrome——候选表只有它那一份，别再抄第二份。
export MOWEN_APPLYPILOT_BROWSER=playwright
export NODE_PATH="$E2E_NODE_MODULES"
CHROME="$("$E2E_NODE_BIN" -e "console.log(require(process.argv[1]).resolveChrome())" "$E2E_HERE/lib/harness.js" 2>/dev/null)"
if [ -z "$CHROME" ]; then echo "[e2e] no Chrome resolved: delivery step cannot launch a browser"; exit 2; fi
export MOWEN_CHROME="$CHROME"
# 生成那一路用的不是 playwright 那一支，而是 tool/nuphus 那 19 个 browser_* 工具 + 常驻 Chrome（chromedp），
# 它读另一组变量：缺省刻意拉**可见**窗口（让用户看得见自动化在点什么），测试里必须显式 headless；
# Chrome 路径也要钉死——不指二进制的话 chromedp 会自己去下载一份，本机那条路上就多一枚网络依赖。
export NUPHUS_HEADLESS=1
export NUPHUS_CHROME_PATH="$CHROME"
# 第 13 节「求职档案」那一支要问模型一次。这里把 mock 供应商的回话钉成一段带 JSON 的话，
# 整条链（读正文 → 抽草稿 → 保存 → 下一轮现读）就能在没有真模型的路上跑通；
# 值只走 ASCII：Git Bash 给原生 exe 的环境串按 GBK 重编码，中文进去就是乱码正文。
# 只有 Provider:"mock" 的客户端读这一格，本套件其余部分走 fake_llm 那个 HTTP 假服务，不受影响。
export MOWEN_MOCK_REPLY='{"name":"zhang san","email":"zs@example.com","phone":"13800000000","location":"Shanghai","title":"Go engineer","years_exp":6,"skills":["Go","PostgreSQL"],"preferences":{"target_roles":["Go backend"],"locations":["Shanghai"],"remote_ok":true,"min_salary":300000,"exclude_words":[],"min_score":0.6,"max_per_company":2,"max_per_round":20}}'
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_workflow.log" || exit 2

# ── 3. 建 worker（verify 脚本靠它落进应用主上下文；工作流面板自身不依赖它）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-workflow")" || exit 2
# 第 17 节「生成工作流」那一支的第二名员工：模型指向 fake_llm_browser，简历夹具落在他的工作目录里。
# 为什么单开一名：回放时 browser_upload 的相对路径是按「这个员工的工作目录」解析的
# （web/applypilot_step_runner.go 的 stepContext），而 WID 那一名的目录里已经有一堆别的夹具；
# 更要紧的是这一段要让生成链自己去弹一次模型——混用一名的话，那一次弹的是哪一家的剧本都说不清。
WID2="$(e2e_create_worker "$E2E_PORT" "$E2E_SBPORT" "e2e-workflow-browser")" || exit 2

# ── 4. 跑 Playwright 验证（真实菜单点击 + 面板按钮 + 接口交叉校验）
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_E2E_BOARD_BASE="http://127.0.0.1:$E2E_BPORT" \
MOWEN_E2E_SBPORT="$E2E_SBPORT" \
MOWEN_E2E_RESUME_NAME="$RESUME_NAME" \
MOWEN_E2E_ROOT="$(cygpath -w "$DATA_DIR/.mowen" 2>/dev/null || echo "$DATA_DIR/.mowen")" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_workflow.js" "$WID" "$WID2"
RC=$?

# ── 5. 第 31 轮 N-16：生成跑到一半把进程杀掉，重启之后那一行必须自己收成「失败」并点名
#
#     为什么只能靠「换一个进程」造这一枚：status=generating 只有一个写者（Generate 在派发之前那一笔），
#     收尾又只有那一个进程里的 finish 会写。进程被杀＝那句「还在跑」从此没人认领。
#     去手写库里那一列不算覆盖：验的正是启动清扫那一条 UPDATE，不能把它当成被测对象。
#     seed 一退就杀：那一轮剧本要在假站上走完九步（几秒起），几百毫秒内绝不会自己收尾。
if [ "$RC" -eq 0 ]; then
  echo "[e2e] 第 5 节：种一枚「生成中」，然后杀掉正在跑它的那个进程"
  MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
  MOWEN_E2E_SEED_FILE="$E2E_RUNDIR/stale_seed.txt" \
  MOWEN_E2E_JOB_URL="$MOWEN_FAKE_BOARD_BASE/jobs/9001" \
  MOWEN_E2E_RESUME_NAME="$RESUME_NAME" \
  NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_workflow_restart.js" seed "$WID2"
  RC_SEED=$?
  if [ "$RC_SEED" -ne 0 ]; then
    RC=$RC_SEED
    echo "[e2e] 种「生成中」这一格没落下去，重启那一节没有靶子，跳过"
  else
    e2e_kill_port "$E2E_PORT"
    i=0
    while [ "$i" -lt 20 ] && e2e_port_in_use "$E2E_PORT"; do
      e2e_sleep_ms 400
      i=$((i + 1))
    done
    if e2e_port_in_use "$E2E_PORT"; then
      echo "[e2e] 旧服务没让端口 $E2E_PORT 空出来 —— 重启那一格会连到旧进程（假阳性）"
      RC=2
    elif e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_workflow_restart.log"; then
      MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
      MOWEN_E2E_SEED_FILE="$E2E_RUNDIR/stale_seed.txt" \
      MOWEN_E2E_SERVER_LOG="$(e2e_prod_log "$DATA_DIR")" \
      NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_workflow_restart.js" check "$WID2"
      RC2=$?
      [ "$RC2" -ne 0 ] && { RC=$RC2; echo "[e2e] 重启那一格失败，附日志尾部："; e2e_tail_log "$E2E_RUNDIR/server_workflow_restart.log" 25; }
    else
      echo "[e2e] 重启那一格服务起不来"
      RC=2
    fi
  fi
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_BPORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_SBPORT"; then RC=2; fi

e2e_report "workflow" "$RC" "$T0"
exit $RC
