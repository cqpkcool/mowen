#!/usr/bin/env bash
# 一键验证：分支管理弹层 + AI 初始化仓库 + 目录一支（打开/切换工作目录）（真进程 + 真浏览器 + 真 git）。
#
# 守护的硬指标（详见 verify_branch_pop.js 头部注释）：
#   1) 芯片 → 弹层 → 列表/搜索/新建/检出 的整条浏览器链（class、computed display、焦点）
#   2) 建完即切：芯片与弹层列表**同时**换新读数
#   3) 非仓库工作区 → 初始化两步流：textarea 里编辑的清单原样落到磁盘，且真建出仓库
#   4) 目录一支：弹出选择器 → 上级 → 点中兄弟目录 → 选择，之后芯片/文件面板/库里 workingDir 三处同换
#   5) 全程零 console.error / 零 pageerror
#
# 夹具为什么用真 git 而不是手搭 refs：本套件验的就是「真检出动了 HEAD」，
# 假 refs 只能证明前端渲染了回包，证明不了工作树真的换了分支。
# 因此开头 `command -v git` 缺席直接退 2（环境不适用），不算断言失败。
#
# 用法：bash e2e/run_branch_pop.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8427）
#   MOWEN_FAKE_PORT  假模型端口（默认 8426）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8427}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8426}"
DATA_DIR="$E2E_RUNDIR/.mowen-branch-pop"
WS_ROOT="$E2E_RUNDIR/ws"
REPO_DIR="$WS_ROOT/repo"
PLAIN_DIR="$WS_ROOT/plain"
# D 支（切换工作目录）的目标：兄弟目录里放一个夹具标记文件，
# 选择器点「上级」就看得见它，切换后文件面板列出它才算「真的落到新目录」。
SWITCH_DIR="$WS_ROOT/switched"
# D 支的切换目标：必须是 plain 的**兄弟**目录（选择器从 plain 出发点一次「上级」就到），
# 且预先建好——切换后它是非仓库，正好让分支芯片改读「没有可用的本地分支」。
SWITCH_DIR="$WS_ROOT/switched"

e2e_init "branch_pop" || exit 2
e2e_require_bin || exit 2
if ! command -v git >/dev/null 2>&1; then
  echo "[e2e] 本机没有 git —— 本套件需要真 git，判为环境不适用（退出 2）。"
  exit 2
fi

T0=$(e2e_now)

# ── 1. 工作区夹具（每次全新：先删后建，避免上轮残留让「非仓库」前提变假）
rm -rf "$WS_ROOT"
mkdir -p "$REPO_DIR" "$PLAIN_DIR" "$SWITCH_DIR"
printf '1\n' > "$REPO_DIR/a.txt"
(
  cd "$REPO_DIR" &&
  git init -q -b main &&
  git add -A &&
  git -c user.name=e2e -c user.email=e2e@invalid commit -q -m "chore: fixture init" &&
  git -c user.name=e2e -c user.email=e2e@invalid commit -q --allow-empty -m "chore: fixture second" &&
  git branch dev &&
  git branch feat/old
) || { echo "[e2e] 夹具仓库建不出来"; exit 2; }
printf 'plain file\n' > "$PLAIN_DIR/b.txt"
printf 'switched fixture\n' > "$SWITCH_DIR/switched-here.txt"

# cygpath -m：JSON 里要 Windows 反斜杠路径；Git Bash 的 /d/... 服务端认不得
win() { cygpath -m "$1"; }

# ── 2. 假模型 + 被测服务
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_branch_pop.log" || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_branch_pop.log" || exit 2

# ── 3. 两个 worker：一个带真 git 仓库工作区，一个带非仓库工作区。
#    不走 e2e_create_worker：它不支持 workingDir，而 workingDir 正是本套件的全部前提。
create_worker() {
  local name="$1" dir="$2" raw wid
  raw=$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$E2E_PORT/api/ai/workers" \
    -H 'Content-Type: application/json' \
    -d "{\"name\":\"$name-$$-$RANDOM\",\"role\":\"assistant\",\"workingDir\":\"$(win "$dir")\",\"modelConfig\":{\"provider\":\"openai\",\"model\":\"fake-1\",\"baseUrl\":\"http://127.0.0.1:$E2E_FPORT/v1\",\"apiKey\":\"sk-test\",\"thinking\":false,\"maxRetries\":0,\"timeoutMs\":120000,\"temperature\":0.7}}")
  wid=$(printf '%s' "$raw" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.id)}catch(e){console.log('')}})")
  if [ -z "$wid" ]; then
    echo "[e2e] 创建 worker 失败（$name），原始响应："
    printf '%.600s\n' "$raw"
    return 2
  fi
  echo "[e2e] worker($name) = $wid" >&2
  printf '%s' "$wid"
}
WID_REPO="$(create_worker e2e-branch-repo "$REPO_DIR")" || exit 2
WID_PLAIN="$(create_worker e2e-branch-plain "$PLAIN_DIR")" || exit 2

# ── 4. 浏览器断言
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_PLAIN_DIR="$PLAIN_DIR" \
MOWEN_SWITCH_DIR="$SWITCH_DIR" \
NODE_PATH="$E2E_NODE_MODULES" \
  "$E2E_NODE_BIN" "$E2E_HERE/verify_branch_pop.js" "$WID_REPO" "$WID_PLAIN"
RC=$?

# ── 5. 磁盘收口：浏览器断言只看到 .git 存在，HEAD/提交历史必须 shell 亲验
if [ "$RC" -eq 0 ]; then
  ( cd "$PLAIN_DIR" && git rev-parse --verify -q main ) >/dev/null 2>&1 \
    || { echo "[e2e] 收口失败：plain 工作区没有 main 分支"; RC=1; }
  subj=$( (cd "$PLAIN_DIR" && git log -1 --format=%s) 2>/dev/null )
  [ "$subj" = "chore: initialize repository" ] \
    || { echo "[e2e] 收口失败：plain 首次提交信息是「$subj」"; RC=1; }
  ( cd "$REPO_DIR" && git rev-parse --verify -q e2e/new-br ) >/dev/null 2>&1 \
    || { echo "[e2e] 收口失败：仓库里没有 e2e/new-br"; RC=1; }
  head_ref=$( (cd "$REPO_DIR" && git symbolic-ref --short HEAD) 2>/dev/null )
  [ "$head_ref" = "main" ] \
    || { echo "[e2e] 收口失败：仓库 HEAD 在「$head_ref」，应为点行检出后的 main"; RC=1; }
fi

if [ "$RC" -ne 0 ]; then
  echo "[e2e] 失败，附服务端日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_branch_pop.log" 25
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "branch_pop" "$RC" "$T0"
exit $RC
