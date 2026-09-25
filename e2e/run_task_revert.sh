#!/usr/bin/env bash
# 一键验证：任务级回退（任务行 ↩ → 预览弹窗 → 真的把文件换回该任务开工之前）+ 本机没有 git 时整类隐藏。
#
# 两格套件跑在**同一份数据目录**上，第二格靠重启服务把 git 关掉 —— 顺序本身是判据的一部分：
#   第 1 格（有 git）：两轮真写盘 → 回退任务 A → 回退任务 B，判据是磁盘字节，不是界面读数。
#   第 2 格（MOWEN_GIT_BIN=off，同一份库）：历史里明明白白留着可回退的凭据，而本机跑不动 git，
#     于是整类入口一枚都不许出现。若只跑第 1 格，把闸门写成 `if (d.git)` 少拦一处照样全绿 ——
#     而那正是商业用户最常见的那台机器（没装 git 的同事）。
#
# 守护的硬指标（断言全文见两个 verify_*.js 头部）：
#   1) ↩ 画不画 = canRevert（数据侧的历史事实）且 gitUiOn()（机器侧的现在），两个条件谁都不许省
#   2) 弹窗清单与后端将要执行的那份同源：POST 不回传清单，前端只点「哪个任务」
#   3) 基准取该任务开工时那张影子 tree：回退 A 回到最初、回退 B 回到 A 之后 —— 两个基准同框可见
#   4) 范围只到该任务点名的路径：用户自己的文件（keep）分毫未动，added 由 A 建就由 A 删
#   5) 「本任务之后又被改过」必须橙色提醒并整段说明，不许替用户决定
#   6) 回退后轮末收据芯片仍在（files_json 是历史事实，本功能不改写它）
#   7) 没有 git 时：分支芯片 +「没有可用的本地分支」说明芯片 + ↩ + 明细行的 diff 入口全不画，
#      但目录芯片仍点得开（它不是 git 功能），且每一行都说明「为什么不能点」
#
# 为什么必须真 git + 真浏览器 + 真磁盘：这三条承诺全跨层（库里 canRevert → 前端渲染 → 影子库裁决
# → 落盘字节），任何单层测不出来；而「弹窗关了、toast 说已回退、盘上没动」在本功能里长得像成功。
#
# 用法：bash e2e/run_task_revert.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8437）
#   MOWEN_FAKE_PORT  假模型端口（默认 8436）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件（否则测旧页面）。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8437}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8436}"
DATA_DIR="$E2E_RUNDIR/.mowen-task-revert"
WS_DIR="$E2E_RUNDIR/ws-revert"

e2e_init "task_revert" || exit 2
e2e_require_bin || exit 2

# ── 0. 第 1 格的前提是本机真有 git（影子快照靠它）。缺了就直接退 2：环境不适用，不是功能缺陷。
if ! command -v git >/dev/null 2>&1; then
  echo "[e2e] 本机没有 git —— 第 1 格（回退整条链）无从跑起，判为环境不适用（退出 2）。"
  exit 2
fi

T0=$(e2e_now)

# ── 1. 工作区夹具：每次全新（残留会让「开工之前」变成上一轮的某个中间态 ⇒ 假绿/假红都有）
#     pre 带 CRLF：回退的判据是**逐字节**，夹具若只有 LF 就测不出「换行被改写」这一类缺陷。
rm -rf "$WS_DIR"
# 数据目录同样每次全新：本套件按**行序**认任务（第 1 行=轮 A、第 2 行=轮 B），
# 上一轮卡死的 run 或多余的行会把这两行挤掉，于是 R4 之后全在读错任务。
rm -rf "$DATA_DIR"
mkdir -p "$WS_DIR"
printf 'before task A\r\nsecond line keeps CRLF\r\n' > "$WS_DIR/e2e-revert-pre.txt"
printf 'this file belongs to the user, not to any task\r\n' > "$WS_DIR/e2e-revert-keep.txt"

# cygpath -m：JSON 里要 Windows 路径；Git Bash 的 /d/... 服务端认不得
win() { cygpath -m "$1"; }
WS_WIN="$(win "$WS_DIR")"

# ── 2. 假模型 + 被测服务
#     剧本：轮 A 改 pre 并新建 added，轮 B 只改 pre（走 run_terminal_cmd 的 shell 重定向，
#     工具层看不见写盘，只有影子快照量得到 —— 回退的清单正是从那份快照来的）。
e2e_start_fake "$E2E_HERE/fake_llm_revert.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_task_revert.log" || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_task_revert.log" || exit 2

# ── 3. 建 worker：不走 e2e_create_worker（它不支持 workingDir，而工作目录是本套件的全部前提）
create_worker() {
  local name="$1" dir="$2" raw wid
  raw=$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$E2E_PORT/api/ai/workers" \
    -H 'Content-Type: application/json' \
    -d "{\"name\":\"$name-$$-$RANDOM\",\"role\":\"assistant\",\"workingDir\":\"$dir\",\"modelConfig\":{\"provider\":\"openai\",\"model\":\"fake-1\",\"baseUrl\":\"http://127.0.0.1:$E2E_FPORT/v1\",\"apiKey\":\"sk-test\",\"thinking\":false,\"maxRetries\":0,\"timeoutMs\":120000,\"temperature\":0.7}}")
  wid=$(printf '%s' "$raw" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.id)}catch(e){console.log('')}})")
  if [ -z "$wid" ]; then
    echo "[e2e] 创建 worker 失败（$name），原始响应："
    printf '%.600s\n' "$raw"
    return 2
  fi
  echo "[e2e] worker($name) = $wid" >&2
  printf '%s' "$wid"
}
WID="$(create_worker e2e-revert "$WS_WIN")" || exit 2

# ── 4. 第 1 格：有 git 的完整回退链（页内验 DOM，页外逐字节验磁盘）
echo "[e2e] 第 1 格：回退整条链（真 git + 真写盘）"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_FAKE_URL="http://127.0.0.1:$E2E_FPORT" \
MOWEN_E2E_WS="$WS_WIN" \
NODE_PATH="$E2E_NODE_MODULES" \
  "$E2E_NODE_BIN" "$E2E_HERE/verify_task_revert.js" "$WID"
RC=$?

# ── 5. 磁盘收口（浏览器断言只看得到那两个文件；「没多写、没留下痕迹」要 shell 亲验）
if [ "$RC" -eq 0 ]; then
  # 用 node 而不是 ls/cmp：本机 Git Bash 可能缺 coreutils（见 harness.sh 的「精简环境兜底」），
  # 而且这里的判据是**字节** —— shell 的文本管道会把 CRLF 归一化掉，正好把本功能要保护的东西洗掉。
  if ! "$E2E_NODE_BIN" -e '
    const fs = require("fs");
    const dir = process.argv[1];
    const names = fs.readdirSync(dir).sort().join(",");
    const wantNames = "e2e-revert-keep.txt,e2e-revert-pre.txt";
    const pre = fs.readFileSync(dir + "/e2e-revert-pre.txt");
    // 期望值 = "A-changed"：套件最后一步回退的是**任务 B**，B 的开工基准正是 A 改过那份。
    // 这一条在 shell 里独立再算一遍，是对「基准取的是这一条链最早那张快照、不是会话最初」的
    // 第二处出处 —— 只在页内测的话，R8d 与 R6b 谁把两步的顺序写反都可能自己圆过去。
    const want = Buffer.from("A-changed\r\n");
    const bad = [];
    if (names !== wantNames) bad.push("工作区里的文件是 " + names);
    if (Buffer.compare(pre, want) !== 0) bad.push("pre 的字节是 " + JSON.stringify(String(pre)));
    if (fs.existsSync(dir + "/.git")) bad.push("工作区被建出了仓库（影子快照不该碰用户的 .git）");
    if (bad.length) { console.log("[e2e] 收口失败：" + bad.join(" · ")); process.exit(1); }
  ' "$WS_WIN"; then RC=1; fi
fi

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 第 1 格失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_task_revert.log" 25
  echo "[e2e] 附假模型剧本："
  curl -s -m 3 --noproxy '*' "http://127.0.0.1:$E2E_FPORT/__log" | head -c 900
  echo
fi

# ── 6. 第 2 格：把 git 关掉，重跑同一个界面
#
#     为什么用「重启服务」而不是「新建一个 worker」：HasGitBin 在进程内只探测一次并缓存，
#     这正是产品行为（装完 git 不该让已经画出来的界面当场变样）。所以要让 git 变 false，
#     唯一诚实的办法是换一个进程 —— 顺带也验了「重启后凭据仍在库里、闸门仍读得到 false」。
#     环境变量必须在 e2e_start_server **之前** export：那里面是 exec 起进程，
#     额外参数走的是 argv（只有 --debugLog/--rootDir 会被解析），MOWEN_GIT_BIN=off 只有
#     继承进进程环境才生效。
echo "[e2e] 第 2 格：MOWEN_GIT_BIN=off，同一份数据目录重启服务"
e2e_kill_port "$E2E_PORT"
i=0
while [ "$i" -lt 20 ] && e2e_port_in_use "$E2E_PORT"; do
  e2e_sleep_ms 400
  i=$((i + 1))
done
if e2e_port_in_use "$E2E_PORT"; then
  echo "[e2e] 旧服务没让端口 $E2E_PORT 空出来 —— 第 2 格会连到旧进程（假阳性），中止。"
  e2e_listeners "$E2E_PORT" | while read -r line; do printf '[e2e][FATAL]   %s\n' "$line"; done
  RC=2
else
  export MOWEN_GIT_BIN=off
  if e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_task_revert_nogit.log"; then
    MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
    MOWEN_E2E_WS="$WS_WIN" \
    NODE_PATH="$E2E_NODE_MODULES" \
      "$E2E_NODE_BIN" "$E2E_HERE/verify_git_off_ui.js" "$WID"
    RC2=$?
    [ "$RC2" -ne 0 ] && { RC=$RC2; echo "[e2e] 第 2 格失败，附日志尾部："; e2e_tail_log "$E2E_RUNDIR/server_task_revert_nogit.log" 25; }
  else
    echo "[e2e] 第 2 格服务起不来"
    RC=2
  fi
  unset MOWEN_GIT_BIN
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "task_revert" "$RC" "$T0"
exit $RC
