#!/usr/bin/env bash
# e2e 共享编排基座 —— 由各 run_*.sh source，不可单独执行。
#
# 存在理由（见 docs/frontend-e2e-analysis.md §3）：
#   三个套件原本各自实现「起进程 / 起服务 / 建 worker / 收进程」，约 81% 逐行重复。
#   重复本身不是问题，问题是 P0-1（cleanup 杀不掉真进程）被同步复制了三份。
#   把「进程、端口、路径」这类必须一致的机制收敛到唯一实现后，
#   套件脚本只保留自己特有的东西：哪个假模型、哪个断言脚本、哪个端口。
#
# 本文件负责的条件与红线（附录 B）：
#   R1 后台进程必须 exec          —— 否则 $! 是子 shell，taskkill 杀不到真进程
#   R2 taskkill 一律 /T /F        —— 项目既有红线
#   R3 退出后必须断言端口已释放    —— 孤儿会导致「跑旧二进制还报 PASS」的假阳性
#   R4 端口与数据目录按套件唯一    —— 本机 SQLite 单连接，并发写会 database is locked
#   R8 路径一律 pwd -W（Windows 风格）—— Git Bash 的 /d/... 传给 node 会 MODULE_NOT_FOUND
#   R9 服务必须设 NO_PROXY        —— Go 走系统代理会 connect refused
#
# 用法（在 run_*.sh 里）：
#   #!/usr/bin/env bash
#   # shellcheck source=lib/harness.sh
#   source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W)/lib/harness.sh" 2>/dev/null \
#     || source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib/harness.sh"
#   e2e_init "suite-name"           # 解析 HERE/ROOT/NODE_BIN/BIN，创建 .run
#   e2e_require_bin
#   e2e_start_fake  "$HERE/fake_llm.js" "$FPORT" "$RUNDIR/fake.log"
#   e2e_start_server "$RUNDIR/.mowen-suite" "$PORT" "$RUNDIR/server.log"
#       ↑ 那份 server.log 是**拼出来的**：子进程自己的 stdout/stderr（只剩 panic）+ 产品日志的
#         现值。为什么不是重定向那一份，见 e2e_pull_log；要更新的现值就再 pull 一次。
#   WID="$(e2e_create_worker "$PORT" "$FPORT" "e2e-suite")"
#   e2e_run_verify "$HERE/verify_x.js" "$WID"   # 内部会 trap 后自检端口
#
# 退出码语义（全项目统一，附录 B-6）：0=全通过 · 1=断言失败 · 2=环境/脚本异常

set -u

# ─────────────────────────────────────────────────────────────── 路径解析
# pwd -W 优先：Git Bash 下取 Windows 风格路径。
# ⚠️ 传给 Windows 原生程序（node.exe / server.exe）必须是这种形式。
_winpwd() { pwd -W 2>/dev/null || pwd; }

_E2E_SRC="${BASH_SOURCE[0]}"
[ "$_E2E_SRC" = "${_E2E_SRC%/*}" ] && _E2E_SRC="./$_E2E_SRC"
_E2E_LIB_DIR="$(cd "${_E2E_SRC%/*}" && _winpwd)"
E2E_HERE="$(cd "$_E2E_LIB_DIR/.." && _winpwd)"
E2E_ROOT="$(cd "$E2E_HERE/.." && _winpwd)"
E2E_RUNDIR="$E2E_HERE/.run"

E2E_NODE_BIN="${NODE_BIN:-C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-6/node.exe}"
E2E_NODE_MODULES="${NODE_MODULES:-C:/Users/alen/.workbuddy/binaries/node/workspace/node_modules}"
E2E_BIN="${MOWEN_E2E_BIN:-$E2E_ROOT/server.exe}"

# 本次 run 起的后台 PID（供 cleanup 使用）
_E2E_PIDS=()
_E2E_PORTS=()
E2E_SUITE="unnamed"

# ─────────────────────────────────────────────── 精简环境兜底 ──
# 本机 Git Bash 可能缺 coreutils（sleep/seq/tail/head/date/env/dirname）。
# 以下 helper 优先用原生工具，缺失时回落 bash 内建 / node（E2E_NODE_BIN 必存在）。
# e2e_sleep_ms <毫秒>
e2e_sleep_ms() {
  local ms="$1"
  if command -v sleep >/dev/null 2>&1; then
    sleep "$(printf '%d.%03d' $((ms / 1000)) $((ms % 1000)))"
  else
    "$E2E_NODE_BIN" -e "setTimeout(function(){},$ms)"
  fi
}
# e2e_now → epoch 秒（bash 内建 printf %()T，替代 date +%s）
e2e_now() { printf '%(%s)T' -1; }
# e2e_tail_log <file> <行数>
e2e_tail_log() {
  local f="$1" n="$2"
  if command -v tail >/dev/null 2>&1; then
    tail -"$n" "$f"
  else
    "$E2E_NODE_BIN" -e "const fs=require('fs');const L=fs.readFileSync(process.argv[1],'utf8').trimEnd().split(/\r?\n/);console.log(L.slice(-Number(process.argv[2])).join('\n'))" "$f" "$n"
  fi
}
# e2e_prod_log <dataDir> [启动参数...] → 产品自己那份日志的路径。
#
# 2026-10-07 起日志只有这一个出口：交付的 exe 是 GUI 子系统（双击起来名下压根没有控制台），
# 而 stdout/stderr 那半份拷贝随「藏控制台」整族一起删了（理由见 src/internal/common/log.go 顶注）。
# 子进程的 stdout 上从此只剩 panic 与 Go 运行时那几句 —— 判据要读的是这份文件，不是重定向那一份。
# 数据根取命令行上写的那一份（--rootDir=…），没写就是 harness 自己会补的 <dataDir>/.mowen。
e2e_prod_log() {
  local dir="$1"; shift
  local a root=""
  for a in "$@"; do
    case "$a" in --rootDir=*) root="${a#--rootDir=}" ;; esac
  done
  [ -n "$root" ] || root="$dir/.mowen"
  printf '%s\n' "$root/log/server.log"
}

# e2e_pull_log <产品日志> <抓取文件> [console 那半]
#   把两半拼进抓取文件：先是子进程自己的 stdout/stderr（panic 归它，缺省名 <抓取文件>.console），
#   再是产品日志的**现值**。判据因此照旧读那一个抓取文件，不用管这两半分别从哪来。
#
#   重复调用是安全的：每次都从这两半**重建**，而本仓的日志判据全是 grep -q（快照重复不影响判决）。
#   要按进程切分（同一数据根上两个实例写同一份文件）时别用这一格，见 run_instance_lock.sh 的 B 段。
e2e_pull_log() {
  local prod="$1" log="$2" con="${3:-$2.console}"
  { cat "$con" 2>/dev/null; echo; cat "$prod" 2>/dev/null; } > "$log"
  return 0
}

# e2e_listeners <port> → 该端口 LISTENING 行（纯 bash 解析 netstat，不依赖 grep/sed）
e2e_listeners() {
  local port="$1"
  MSYS_NO_PATHCONV=1 netstat -ano 2>/dev/null | while read -r _p _l _f st pid; do
    [ "${st:-}" = "LISTENING" ] || continue
    case "${_l:-}" in *":$port") printf '%s %s %s\n' "${_l:-}" "$st" "${pid:-}";; esac
  done
}

# ─────────────────────────────────────────────────────────────── 端口探测
# e2e_port_in_use <port>
# 用 /dev/tcp 而非解析 netstat：netstat 输出列格式随 Windows 版本/语言变化，
# 而 /dev/tcp 是本仓库 runtime（Git Bash bash）内建能力，已在实机验证可用。
e2e_port_in_use() {
  local port="$1" fd=9
  (exec {fd}<>"/dev/tcp/127.0.0.1/$port") >/dev/null 2>&1 && {
    exec {fd}<&- {fd}>&- 2>/dev/null
    return 0
  }
  return 1
}

# ─────────────────────────────────────────────────────────────── 初始化
# e2e_init <suite-name>
e2e_init() {
  E2E_SUITE="$1"
  mkdir -p "$E2E_RUNDIR"
}

# e2e_require_bin 检查可执行文件存在（缺失时给出可直接复制的构建命令）
e2e_require_bin() {
  if [ ! -f "$E2E_BIN" ]; then
    echo "[e2e] 找不到可执行文件: $E2E_BIN"
    echo "[e2e] 先构建： cd src && go build -o ../server.exe ./cmd/server"
    return 2
  fi
  if [ ! -f "$E2E_NODE_BIN" ]; then
    echo "[e2e] 找不到 node：$E2E_NODE_BIN"
    return 2
  fi
  return 0
}

# ─────────────────────────────────────────────────────────────── 进程管理
#
# ⚠️⚠️ 本平台最关键的一条经验（实机核出，见 docs/frontend-e2e-analysis.md §3.1）：
#
#   Git Bash / MSYS2 下 `$!` 【不等于】被启动进程的 Windows PID。
#
#   实测：`node server &` 后 `$!` = 1626，而真正 LISTENING 端口的是 PID 23800，
#         `taskkill /PID 1626 /T /F` 直接报「错误: 没有找到进程 "1626"」。
#   因此任何依赖 `$!` 的清理方案在这个平台上都不可靠——不只是「子 shell PID」的
#   问题（那只是它的一个子集），而是 $| 本身与 Windows 进程表不一致。
#
#   可靠做法：**按端口反查 PID 再杀**（netstat → 取监听该端口的 PID → taskkill /T /F）。
#   PID 式清理仅作为兜底保留。

# e2e_pids_on_port <port> —— 输出监听该端口的 PID 列表（可能为空）
e2e_pids_on_port() {
  MSYS_NO_PATHCONV=1 netstat -ano 2>/dev/null \
    | grep ":$1 .*LISTENING" \
    | awk '{print $NF}' \
    | sort -u
}

# e2e_kill_port <port> —— 按端口杀进程（主清理手段）
# ⚠️ R2：`/T /F` 必须带。/F /PID 只杀指定进程，不杀子进程树（P0-1 直接成因）。
e2e_kill_port() {
  local port="$1" p n=0
  for p in $(e2e_pids_on_port "$port"); do
    MSYS_NO_PATHCONV=1 taskkill /PID "$p" /T /F >/dev/null 2>&1
    n=$((n + 1))
  done
  return 0
}

# e2e_kill_tree <pid> —— 按 PID 杀（兜底手段，见上方警告）
e2e_kill_tree() {
  local pid="$1"
  [ -z "$pid" ] && return 0
  MSYS_NO_PATHCONV=1 taskkill /PID "$pid" /T /F >/dev/null 2>&1
  return 0
}

# e2e_register <pid> [port]
e2e_register() { _E2E_PIDS+=("$1"); [ $# -ge 2 ] && _E2E_PORTS+=("$2"); return 0; }

# e2e_cleanup —— 由 trap EXIT 调用，同时在各 run_*.sh 末尾显式调用一次
e2e_cleanup() {
  local pid port
  # 主：按端口反查 PID 后杀（唯一在 Git Bash 上可靠的方式）
  for port in "${_E2E_PORTS[@]:-}"; do
    [ -n "$port" ] && e2e_kill_port "$port"
  done
  # 兜底：按 $! 捕获的 PID 再杀一次（多数情况下找不到进程，无害）
  for pid in "${_E2E_PIDS[@]:-}"; do
    [ -n "$pid" ] && e2e_kill_tree "$pid"
  done
  _E2E_PIDS=()
  _E2E_PORTS=()
}
trap e2e_cleanup EXIT

# e2e_assert_port_free <port> [waitSecs]
# P0-1 第 3 层防护：不假设「机制上应该没问题」，直接验端口真的释放了。
# 孤儿进程本身不会让测试失败，它会让下一轮连到旧二进制并报 PASS —— 这是假阳性，
# 比 FAIL 危险得多，因此必须显式阻断。
e2e_assert_port_free() {
  local port="$1" secs="${2:-6}" i
  for ((i = 0; i < secs * 2; i++)); do
    e2e_port_in_use "$port" || return 0
    e2e_sleep_ms 500
  done
  echo ""
  echo "[e2e][FATAL] 端口 $port 在 cleanup 后仍被占用 —— 存在孤儿进程。"
  echo "[e2e][FATAL] 后续套件可能连到旧二进制并虚假通过，必须先清理："
  e2e_listeners "$port" | while read -r line; do printf '[e2e][FATAL]   %s\n' "$line"; done
  echo "[e2e][FATAL] 手工清理： MSYS_NO_PATHCONV=1 taskkill /PID <上面的 PID> /F /T"
  return 1
}

# e2e_require_free_port <port>
# 启动前闸门：端口必须空闲。若已被占，我们启动的实例会 bind 失败，
# 而就绪探测仍会「成功」（打到别人的服务）—— 即 §3.1 那条假阳性链。
# 宁可在这里 fail-fast，也不要跑一轮假的通过。
e2e_require_free_port() {
  local port="$1"
  if e2e_port_in_use "$port"; then
    echo "[e2e][FATAL] 端口 $port 启动前已被占用——继续会导致「连到别人的服务还报通过」。"
    e2e_listeners "$port" | while read -r line; do printf '[e2e][FATAL]   %s\n' "$line"; done
    echo "[e2e][FATAL] 清理： MSYS_NO_PATHCONV=1 taskkill /PID <PID> /F /T"
    return 2
  fi
  return 0
}

# ─────────────────────────────────────────────────────────────── 假模型
# e2e_start_fake <jsFile> <port> <logFile> [args...]
# 直接后台起 node（不是「子 shell 再起 node」），所以 $! 就是 node 自身 PID。
e2e_start_fake() {
  local js="$1" port="$2" log="$3"; shift 3
  e2e_require_free_port "$port" || return 2
  echo "[e2e] 启动假模型 :$port"
  "$E2E_NODE_BIN" "$js" "$port" "$@" > "$log" 2>&1 &
  local pid=$!
  e2e_register "$pid" "$port"
  local i
  for i in {1..20}; do
    curl -s -m 2 --noproxy '*' "http://127.0.0.1:$port/__hit" >/dev/null 2>&1 && break
    e2e_sleep_ms 500
  done
  if ! curl -s -m 3 --noproxy '*' "http://127.0.0.1:$port/__hit" >/dev/null; then
    echo "[e2e] 假模型未就绪（端口 $port）"
    e2e_tail_log "$log" 8
    return 2
  fi
  return 0
}

# ─────────────────────────────────────────────────────────────── 被测服务
# e2e_start_server <dataDir> <port> <logFile> [额外环境变量赋值...]
#
# ⚠️ R1：这里必须用 exec。
#   ( cd X && CMD >log ) &        → bash fork 两层，$! 捕到的是外层【子 shell】PID，
#                                   taskkill 杀它 ≠ 杀 CMD → CMD 成为孤儿（P0-1）
#   ( cd X && exec CMD >log ) &   → exec 用 CMD 替换进程映像，PID 不变，$! 就是 CMD
#                                   注意 `exec CMD >log` 的重定向仍生效（属于当前 shell）
e2e_start_server() {
  local dir="$1" port="$2" log="$3"; shift 3
  e2e_require_free_port "$port" || return 2
  mkdir -p "$dir"
  # 数据根必须**显式**递出去，不能靠 cwd。今天这份「每个套件一套数据」的隔离来自
  # ( cd "$dir" && exec ... ) 那个副作用，而产品的缺省根已经改成钉在 exe 所在目录
  # （见 config.defaultRootDir：同一个 exe 从别处拉起时 cwd 会变，数据根跟着变就等于
  # 同一份应用有两套数据）。到那时 $dir 只是工作目录，不再是数据根 —— 所有套件会并到
  # 仓库根下那一份 .mowen 上，既互相污染也污染开发者的真数据。
  # 已经在命令行上给了根的套件不覆盖（run_tray / run_autostart 的漂移段自己选根）。
  local a has_root=1
  for a in "$@"; do
    case "$a" in --rootDir|--rootDir=*) has_root=0 ;; esac
  done
  if [ "$has_root" = "1" ]; then set -- --rootDir="$dir/.mowen" "$@"; fi
  # 托盘自 #68 起是**不写就开着**的默认，而这一条路只管启动服务、一次都不碰屏幕：不摘掉它，
  # 跑一轮套件会在通知区域里挂几十枚图标（每个套件一枚），而图标挂不上的那种会话（断开的
  # RDP、没有通知区域）还要每个进程各等一次 5s 的回执才继续。
  # 自己提了托盘的套件不覆盖 —— 判的是「写没写过」，后写的那一条会赢（run_tray.sh 就是这一类）。
  local has_tray=1
  for a in "$@"; do
    case "$a" in --tray|--tray=*|--no-tray) has_tray=0 ;; esac
  done
  if [ "$has_tray" = "1" ]; then set -- --no-tray "$@"; fi
  echo "[e2e] 启动测试服务 :$port（数据目录 $dir）"
  # 先 export（内建）再 exec：`exec VAR=x cmd` 不是合法赋值形式（bash 会把 VAR=x
  # 当成命令名），且 env 外部命令在精简 Git Bash 里可能缺失；export+exec 仍保证
  # $! 就是服务进程本体（R1）。
  ( cd "$dir" && export NO_PROXY="127.0.0.1,localhost" no_proxy="127.0.0.1,localhost" MOWEN_PORT="$port" \
      && exec "$E2E_BIN" "$@" > "$log.console" 2>&1 ) &
  local pid=$!
  e2e_register "$pid" "$port"
  local i
  for i in {1..40}; do
    curl -s -m 2 --noproxy '*' "http://127.0.0.1:$port/api/ai/workers" >/dev/null 2>&1 && break
    e2e_sleep_ms 500
  done
  # 抓取文件在这里拼一次：起了没起都要有内容可读（失败时下面那句 tail 靠它，
  # 成功时套件紧接着的日志判据也靠它 —— 之后要现值就自己再 pull 一次）。
  e2e_pull_log "$(e2e_prod_log "$dir" "$@")" "$log"
  if ! curl -s -m 3 --noproxy '*' "http://127.0.0.1:$port/api/ai/workers" >/dev/null; then
    echo "[e2e] 服务未就绪（端口 $port）"
    e2e_tail_log "$log" 15
    return 2
  fi
  return 0
}

# ─────────────────────────────────────────────────────────────── worker
# e2e_create_worker <port> <fakePort> <namePrefix>
# 名字带随机后缀：数据目录跨次复用，重名会被服务端以 DUPLICATE_NAME 拒绝（R10）
e2e_create_worker() {
  local port="$1" fport="$2" prefix="$3"
  local name="$prefix-$$-$RANDOM"
  local raw wid
  raw=$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$port/api/ai/workers" \
    -H 'Content-Type: application/json' \
    -d "{\"name\":\"$name\",\"role\":\"assistant\",\"modelConfig\":{\"provider\":\"openai\",\"model\":\"fake-1\",\"baseUrl\":\"http://127.0.0.1:$fport/v1\",\"apiKey\":\"sk-test\",\"thinking\":false,\"maxRetries\":0,\"timeoutMs\":120000,\"temperature\":0.7}}")
  wid=$(printf '%s' "$raw" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{console.log(JSON.parse(s).data.id)}catch(e){console.log('')}})")
  if [ -z "$wid" ]; then
    echo "[e2e] 创建 worker 失败，原始响应："
    printf '%.600s\n' "$raw"
    return 2
  fi
  # ⚠️ 进度信息必须走 stderr：本函数以 WID="$(e2e_create_worker ...)" 调用，
  # echo 到 stdout 会被命令替换一并捕获，导致 workerId 变成 "[e2e] worker = xxx<真实id>"。
  echo "[e2e] worker = $wid" >&2
  printf '%s' "$wid"
}

# ─────────────────────────────────────────────────────────────── 开机自启登记项（平台侧独立核对）
# 两个套件都要「绕开我们自己的输出、直接去问操作系统」：run_autostart.sh 走 CLI，
# run_desktop_autostart.sh 走 HTTP。判据必须只有一份 —— 各写一份的话，改登记位置时
# 只改了一处，另一处就成了「拿旧位置核对新写入」：那条断言会永远绿着，却什么都没说。

e2e_autostart_os() {
  case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*|Windows*) echo windows ;;
    Darwin)                         echo darwin ;;
    *)                              echo linux ;;
  esac
}

# e2e_autostart_desc <os>：给人看的一句「它在哪」
e2e_autostart_desc() {
  case "$1" in
    windows) echo 'HKCU\Software\Microsoft\Windows\CurrentVersion\Run 的 Mowen 值' ;;
    darwin)  echo "$HOME/Library/LaunchAgents/com.mowen.server.plist" ;;
    linux)   echo "${XDG_CONFIG_HOME:-$HOME/.config}/autostart/mowen.desktop" ;;
    *)       e2e_autostart_died "$1" ;;
  esac
}

# ⚠️ 未知平台必须**炸掉整轮**，不能回落到某一侧的分支：
#    认不出 windows 而走进 linux 分支的话，e2e_autostart_exists 永远报「没有登记项」，
#    于是写入段照跑 —— 套件会在用户自己那条登录项上 enable/disable，还一路报 PASS。
#    那是本套判据最坏的一种失效：静默、且破坏的是用户的机器。
#    直接 exit 2（环境异常）而不是 return 非零：调用点写的是 `if entry_exists`，
#    任何非零都会被折叠成「没登记」，正好是这里要避免的那个解释。
e2e_autostart_died() {
  echo "[e2e][FATAL] 认不出本机平台（收到 \"$1\"）：拒绝猜登录项在哪，更拒绝据此改写它" >&2
  exit 2
}

# e2e_autostart_exists <os> —— 登记项此刻在不在。取不到就当「不在」：两套件的写入段
# 都以此决定是否跳过（宁可在自己的临时登记上跑一遍，disable 是幂等的）。
# 注意这条兜底只管「登记项读不到」，不管「平台认不出」—— 后者见上面 e2e_autostart_died。
e2e_autostart_exists() {
  case "$1" in
    windows) MSYS_NO_PATHCONV=1 reg query 'HKCU\Software\Microsoft\Windows\CurrentVersion\Run' /v Mowen >/dev/null 2>&1 ;;
    darwin)  [ -f "$HOME/Library/LaunchAgents/com.mowen.server.plist" ] ;;
    linux)   [ -f "${XDG_CONFIG_HOME:-$HOME/.config}/autostart/mowen.desktop" ] ;;
    *)       e2e_autostart_died "$1" ;;
  esac
}

e2e_autostart_raw() {
  case "$1" in
    windows) MSYS_NO_PATHCONV=1 reg query 'HKCU\Software\Microsoft\Windows\CurrentVersion\Run' /v Mowen 2>/dev/null | tr -d '\r' ;;
    darwin)  cat "$HOME/Library/LaunchAgents/com.mowen.server.plist" 2>/dev/null ;;
    linux)   cat "${XDG_CONFIG_HOME:-$HOME/.config}/autostart/mowen.desktop" 2>/dev/null ;;
    *)       e2e_autostart_died "$1" ;;
  esac
}

# ─────────────────────────────────────────────────────────────── 结果汇总
# e2e_report <suite> <rc> <startEpoch>
e2e_report() {
  local suite="$1" rc="$2" t0="$3"
  local secs=$(( $(e2e_now) - t0 ))
  local verdict
  case "$rc" in
    0) verdict="PASS" ;;
    1) verdict="FAIL" ;;
    *) verdict="ERROR" ;;
  esac
  printf '| %-20s | %-6s | %ss |\n' "$suite" "$verdict" "$secs"
  return "$rc"
}
