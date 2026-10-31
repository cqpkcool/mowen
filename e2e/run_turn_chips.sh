#!/usr/bin/env bash
# 一键验证：轮次进行中的「输入框上方进度条」+ 轮次收尾后的「步骤 i / n」「N 个文件已修改」脚部芯片
#（真进程 + 真浏览器）。
#
# 守护的硬指标（详见 verify_turn_chips.js 头部注释）：
#   1) 进度条在轮次**进行中**就报出「步骤 0 / 3」并真在转（computed animation-name=chipSpin），
#      收尾后整条 hidden 且清空 —— 它是「此刻的仪表盘」，不是另一份历史收据
#   2) 进度条在轮次进行中就能报出文件改动数（/workspace-diff 拿开工快照 vs 此刻现拍），
#      而这一轮的文件是 run_terminal_cmd 用 shell 重定向写的，工具层根本看不见这次写盘
#   3) 同一时刻步骤读数只出现在一处（进度条 or 气泡收据，绝不并存）；一轮只有一行脚部两枚芯片
#   4) 文件芯片只在轮次收尾后出现在气泡里，且刷新后由库里重建
#   5) 明细弹层悬停展开/移开收起（2026-10-08 用户裁定，与 ctxGauge 同一套）：悬停真的改变弹层可见性
#      （选择器与 CSS 脱钩时 display 纹丝不动），且活过本体每 4s 的整段重绘
#   6) 零 todo / 零改动的轮次绝不新增芯片；分支那一枚按后端的 repo 分三态：不是仓库→画「没有可用的本地分支」，
#      是仓库但 HEAD 读不出 / 没问到→什么都不画（把「不知道」画成「没有」就是撒谎）
#   7) 逐文件明细那一行：hover 读得全（路径列被省略号截断，全路径在 title 里），点一行真的开出
#      本轮逐行改动（#fileDiffModal，不再是整份全文预览）；运行中那枚与轮末收据那枚同一条路，
#      展开态要活过进度条每 4s 的整段重绘，刷新后也要还点得开（快照哈希确实落了库）；
#      点不开的只剩两类（非图片二进制 / 无路径），本轮删除那一行反而要点得开
#   8) 「步骤 i / n」与文件那枚同权：悬停出逐行三态（进行中的那行真在转圈）；
#      一个弹层两个入口 ⇒ 灌进去的必须是刚悬停的那一段（切段要真的换内容）；
#      进度条本体、两段触发器、轮末收据那枚**都不许挂 title**（2026-09-30 用户裁定：那枚白色系统
#      气泡与深色弹层是同一份清单说两遍，还是两种长相；C20a/C22/C8d 三处反着钉）
#   9) 步骤段那份清单有两个来源、一个读数出口（pillStepTodos）：实时帧写进内存，历史重建从库里的
#      tool_calls 现推。只有前者时，刷新一个在飞的长任务会「文件那段还在、步骤那段整段消失」——
#      后端的出站总线是 800 条有界环（session_output_bus.go maxBuffer），早年的 todo_write 帧已被
#      挤出去（2026-10-07 用户截图正是这个形状）。C23 钉兜底那半，也钉「尾组换成没有 todo_write 的
#      新一轮 ⇒ 上一轮那份当场作废」（宁缺不假）
#
# 为什么单独一个假模型（fake_llm_steps.js）：需要的是「四步按序的工具调用 + 真流式 tool_calls 分片」，
# fake_llm.js 的随机文本回包既触发不了 todo_write，也量不出影子快照。
#
# 用法：bash e2e/run_turn_chips.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8417）
#   MOWEN_FAKE_PORT  假模型端口（默认 8416）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件（否则测旧页面）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8417}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8416}"
DATA_DIR="$E2E_RUNDIR/.mowen-turn-chips"

e2e_init "turn_chips" || exit 2
e2e_require_bin || exit 2

# ── 0. 本机没有 git 时影子快照不可用 ⇒ 文件芯片必然缺席。这是环境前提，提前 fail-fast，
#       否则跑完只看到「C6 文件芯片不存在」，会被误读成功能缺陷。
if ! command -v git >/dev/null 2>&1; then
  echo "[e2e] 本机没有 git，影子快照不可用（文件芯片无从生成），无法验证本套件"
  exit 2
fi

T0=$(e2e_now)

# ── 1. 假模型：四步剧本（todo_write → shell 写盘 → todo_write → 文本收尾），全程真 SSE 分片
#
# 每步等待放大到 9s：输入框上方的进度条按 RUN_PILL_POLL_MS=4000 轮询 /workspace-diff，
# 而「轮次进行中就报出文件改动数」要求**写盘之后到收尾之间**至少跨过一个轮询点。
# 出厂的 700ms 让整轮只有约 3s，轮询点必然落在写盘之前 ⇒ C3b 会稳定假失败（不是功能缺陷）。
#
# 为什么从 4s → 6s → 9s：进度条上两段入口都要在**轮次进行中**被点开，而这两串各自只能落在
# 自己那段窗口里 ——
#   · C20/C21（步骤段：点开 → 等一次真实重绘 → 收起）约 5s，只能落在
#     「首份 todo 清单到达之后、写盘之前」（那时进度条上只有步骤段，弹层里混进文件行才是接错线）；
#   · C16/C17（文件段：点开 → 等重绘 → 点一行开逐行改动 → 关弹窗）约 6s，只能落在「写盘之后、收尾之前」。
# 6s 时前一段窗口约 6s、后一段约 12s，前者刚好撞上重绘周期就是偶发假红；9s 把两段都拉到约 11s 以上，
# 代价是整轮从约 27s 变成约 39s（套件总时长 +12s）。窗口分配随 D 线性走，改 D 前先照着这两段重算。
export MOWEN_FAKE_STEP_DELAY="${MOWEN_FAKE_STEP_DELAY:-9000}"
e2e_start_fake "$E2E_HERE/fake_llm_steps.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_steps.log" || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_turn_chips.log" || exit 2

# ── 3. 建 worker：出厂 standard 画布即 start→model→branch→{tools→model | end}（2026-09-24 起
#       回喂口上没有独立压缩节点了，压缩长在 model 节点入口上），
#       工具白名单默认全开，todo_write / run_terminal_cmd 都能真执行 —— 不必重置模板。
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-chips")" || exit 2

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_FAKE_URL="http://127.0.0.1:$E2E_FPORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_turn_chips.js" "$WID"
RC=$?

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_turn_chips.log" 25
  echo "[e2e] 附假模型剧本："
  curl -s -m 3 --noproxy '*' "http://127.0.0.1:$E2E_FPORT/__log" | head -c 800
  echo
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "turn_chips" "$RC" "$T0"
exit $RC
