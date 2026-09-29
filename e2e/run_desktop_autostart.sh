#!/usr/bin/env bash
# 一键验证：开机自启的 HTTP 面（真进程 + 真登录项）。
#
# 与 run_autostart.sh 的分工：那套管「命令行能不能登记对」，这套管「界面点下去之后发生的事」。
# 两条通道共用同一个 autostart 包，但接线各不相同 —— HTTP 面独有的一环是**端口来自这个进程
# 此刻真正监听的口**（web.Deps.Port），不是配置里的默认端口；这一格做错，界面上显示
# 「已开启」、开机却起在没人听的地址上。
#
# 守护的硬指标：
#   1) GET 是纯读：连打三次，平台侧的登记项一颗字节都没动
#   2) 我们报的「注册与否」必须与**直接问操作系统**的结果一致（两边各判一次，不互抄）
#   3) 落进登录项的是监听口（8473），不是默认口（8080）—— PWA 图标按 origin 装，端口飘了就点不开
#   4) 非法 action 当场 400，且不落到写入通道
#   5) 漂移态要说实话：换一个端口重启后必须报「已登记但与当前不一致」——
#      界面那句「点一下改回本机」全靠这个布尔才成立，报错了点击会去删而不是改
#   6) 一切核对都以平台侧为准（reg query / 文件内容），不信我们自己那句「已登记」
#
# ⚠️ 写入段是**有条件执行**的：机器上已存在 Mowen 登记项时整段跳过。那条登记可能是用户
#    自己启用的，测试无权覆盖或删除；跳过时如实打 SKIP，不算通过。
#    无论走到哪一步退出，trap 都会用 CLI 再 disable 一次 —— 把一条指向临时构建的登记项
#    留给这台机器，比没有这条登记更糟。
#
# 不在本套件里验的（有归宿，别在这里重造）：随机端口拒登记 / 平台不支持 / 写失败不回读
#   —— 见 desktop_autostart_handler_test.go。那几格要造「端口为 0 的服务」「freebsd 目标」
#   「注册表被拒」，起真进程反而造不出来。
#
# 用法：bash e2e/run_desktop_autostart.sh
# 环境变量：
#   MOWEN_E2E_PORT    第一个服务的端口（默认 8473，必须区别于默认口 8080）
#   MOWEN_E2E_PORT2   漂移段第二个服务的端口（默认 8474）
#   MOWEN_E2E_BIN     待验证可执行文件（默认 ../server.exe）
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

PORT="${MOWEN_E2E_PORT:-8473}"
PORT2="${MOWEN_E2E_PORT2:-8474}"
DATA_DIR="$E2E_RUNDIR/.mowen-desktop-autostart"
# 单实例锁按数据根互斥：第二个服务必须等第一个真退出后才起得来（这正是漂移段的前提）
ROOT_ARG="$DATA_DIR/.mowen"
DEFAULT_PORT=8080   # 配置里的默认口；它出现在登录项里就是取错了端口

e2e_init "desktop_autostart" || exit 2
if [ ! -f "$E2E_BIN" ]; then
  echo "[e2e] 找不到可执行文件: $E2E_BIN"
  echo "[e2e] 先构建： cd src && go build -o ../server.exe ./cmd/server   （前端是 go:embed，改过 static/ 必须重build）"
  exit 2
fi

RC=0
note() { printf '[desk-autostart] %s %s\n' "$1" "$2"; [ "$1" = "FAIL" ] && RC=1; return 0; }

OS="$(e2e_autostart_os)"
ENTRY_DESC="$(e2e_autostart_desc "$OS")"
entry_exists() { e2e_autostart_exists "$OS"; }
entry_raw()    { e2e_autostart_raw "$OS"; }

# norm —— 分隔符与大小写两侧都归一：Go 写进登记项的是反斜杠绝对路径，Git Bash 给的是
# 正斜杠，而 Windows 文件系统本身不区分大小写。不归一的话这条断言只在某一侧写得对时才绿。
norm() { printf '%s' "$1" | tr '\\' '/' | tr 'A-Z' 'a-z'; }

BODY="$E2E_RUNDIR/resp.json"
# api <port> <method> <path> [jsonBody]；状态码进 $CODE，正文留在 $BODY
api() {
  local port="$1" method="$2" path="$3" data="${4:-}"
  CODE=$(curl -s -o "$BODY" -w '%{http_code}' -m 15 --noproxy '*' -X "$method" \
    "http://127.0.0.1:$port$path" ${data:+-H 'Content-Type: application/json' -d "$data"})
  return 0
}

# field <点分路径> → 打印该字段；缺失或 null 打印空串。
# 用 node 解析而不是 grep：grep 分不清「没有这个键」与「键在但值不对」，
# 红了也不知道该去改 handler 还是改断言。
field() {
  "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{let v=JSON.parse(s);for(const k of String(process.argv[1]).split('.')){if(v==null)break;v=v[k]}console.log(v==null?'':v)}catch(e){console.log('')}})" "$1" < "$BODY"
}

# start_on <port> <log> —— 第二个实例：e2e_start_server 的目标口是写死的那个，漂移段用不了
start_on() {
  local port="$1" log="$2" i
  e2e_require_free_port "$port" || return 2
  # --no-tray：托盘自 #68 起是不写就开着的，而这一格量的是「第二个实例照样读得出漂移态」，
  # 不是图标 —— 少摘这一句就是每跑一次在通知区域里多挂一枚。
  ( cd "$DATA_DIR" && export NO_PROXY="127.0.0.1,localhost" no_proxy="127.0.0.1,localhost" MOWEN_PORT="$port" \
      && exec "$E2E_BIN" --no-tray --rootDir="$ROOT_ARG" > "$log" 2>&1 ) &
  e2e_register "$!" "$port"
  for i in {1..40}; do
    curl -s -m 2 --noproxy '*' "http://127.0.0.1:$port/api/ai/workers" >/dev/null 2>&1 && return 0
    e2e_sleep_ms 500
  done
  return 1
}

T0=$(e2e_now)
rm -rf "$DATA_DIR"
mkdir -p "$DATA_DIR" || { echo "[e2e] 建不出数据目录：$DATA_DIR"; exit 2; }

# WROTE —— 本套件是否真的往登录项里写过。它是 trap 的唯一闸门：
# 用户自己的登记绝不能被我们删掉，所以没写过就一次都不 disable。
WROTE=0
guard_exit() {
  local rc=$?
  if [ "$WROTE" = "1" ]; then
    # 走 CLI 而不是 HTTP：退出点可能已经没有服务在监听了。
    ( cd "$DATA_DIR" && NO_PROXY="127.0.0.1,localhost" "$E2E_BIN" --autostart=disable \
        --rootDir="$ROOT_ARG" ) >/dev/null 2>&1
  fi
  e2e_cleanup
  exit "$rc"
}
trap guard_exit EXIT

# ── 0. 起服务：监听口由 MOWEN_PORT 决定，下面第 3 格拿它反证默认口没被写进登录项
e2e_start_server "$DATA_DIR" "$PORT" "$E2E_RUNDIR/server_desktop_autostart.log" || {
  echo "[e2e] 服务起不来，看日志尾部："
  e2e_tail_log "$E2E_RUNDIR/server_desktop_autostart.log" 25
  exit 2
}

# ── 1. GET 是纯读，且报的是平台侧的实话
HAVE_BEFORE=0; entry_exists && HAVE_BEFORE=1
RAW_BEFORE="$(entry_raw)"
for _i in 1 2 3; do api "$PORT" GET /api/desktop/autostart; done
if [ "$CODE" = "200" ]; then
  note PASS "GET 返回 200"
else
  note FAIL "GET 返回 $CODE"; sed -n '1,8p' "$BODY"
fi
if [ "$HAVE_BEFORE" = "0" ] && ! entry_exists; then
  note PASS "连打三次 GET：平台侧仍没有登记项（GET 不写）"
elif [ "$HAVE_BEFORE" = "1" ] && [ "$(entry_raw)" = "$RAW_BEFORE" ]; then
  note PASS "连打三次 GET：平台侧登记项原文未变（GET 不写）"
else
  note FAIL "GET 改动了 $ENTRY_DESC —— 这条最坏：打开菜单就等于开了自启"
fi

PLAT="$(field data.platform)"; SUPPORTED="$(field data.supported)"
if [ "$PLAT" = "$OS" ]; then
  note PASS "GET 报的平台是本机（$PLAT）"
else
  note FAIL "GET 报平台 $PLAT，本机是 $OS"; sed -n '1,8p' "$BODY"
fi
if [ "$SUPPORTED" = "true" ]; then
  note PASS "本机被认成支持自启的平台"
else
  note FAIL "本机平台被判为不支持（supported=$SUPPORTED）：界面上那项会整条不出现"
fi
# 我们答的「注册与否」与直接问操作系统的结果必须一致。两边各判一次才有意义 ——
# 只信自己那句的话，Lookup 读错了键照样报「已登记」。
REG="$(field data.registered)"
if { [ "$HAVE_BEFORE" = "1" ] && [ "$REG" = "true" ]; } || { [ "$HAVE_BEFORE" = "0" ] && [ "$REG" = "false" ]; }; then
  note PASS "registered 与平台侧独立核对一致（$REG）"
else
  note FAIL "registered=$REG，但平台侧$( [ "$HAVE_BEFORE" = "1" ] && echo 有 || echo 没有 )登记项"
fi
LOC="$(field data.location)"
if [ -n "$LOC" ]; then
  note PASS "payload 报了登记位置（$LOC）"
else
  note FAIL "location 为空：界面说不出这条写在哪，用户只能盲点"
fi

# ── 2. 端口钉的是监听口，不是默认口
GOT_PORT="$(field data.port)"
DISPLAY_LINE="$(field data.display)"
ROOT_SEEN="$(field data.rootDir)"
if [ "$GOT_PORT" = "$PORT" ]; then
  note PASS "payload.port = 真正监听的 :$PORT"
else
  note FAIL "payload.port=$GOT_PORT（应为 $PORT）—— 取成了 config.Port()？"
fi
# 判据落在**平台侧原文**上，不落在 display 上：darwin 的登记项是整份 plist，
# display 按设计返回空串（塞一行没法读），只查 display 会让 mac 恒红。
RAW_NOW="$(entry_raw)"
if [ "$HAVE_BEFORE" = "0" ]; then
  note SKIP "尚未登记，端口/数据根的落盘核对放到写入段"
else
  printf '%s' "$RAW_NOW" | grep -q -- "--port=$PORT" \
    && note PASS "登录项原文里能看到 :$PORT" \
    || { note FAIL "登录项原文没有 --port=$PORT"; printf '%s\n' "$RAW_NOW" | sed -n '1,6p'; }
fi
if printf '%s' "$DISPLAY_LINE$RAW_NOW" | grep -q -- "--port=$DEFAULT_PORT"; then
  note FAIL "出现了默认口 :$DEFAULT_PORT —— 开机起在没人听的地址，图标必死"
else
  note PASS "display 与登录项原文都没有被默认口 :$DEFAULT_PORT 污染"
fi
if printf '%s' "$ROOT_SEEN" | grep -qiE '^[a-z]:[/\\]|^[/\\\\]'; then
  note PASS "数据根是绝对路径（$ROOT_SEEN）"
else
  note FAIL "数据根不是绝对路径（$ROOT_SEEN）：开机那次会在系统随手给的 cwd 里新建一座空库"
fi
if printf '%s' "$DISPLAY_LINE" | grep -q -- '--rootDir='; then
  note PASS "display 带了绝对数据根"
elif [ -z "$DISPLAY_LINE" ]; then
  note SKIP "本平台 display 按设计为空（plist 整份 XML 没法塞一行），数据根改看登录项原文"
else
  note FAIL "display 没带 --rootDir：$DISPLAY_LINE"
fi

# ── 3. 非法 action：400 且不落到写入通道
api "$PORT" POST /api/desktop/autostart '{"action":"trun-on"}'
if [ "$CODE" = "400" ] && [ "$(field code)" = "BAD_ACTION" ]; then
  note PASS "非法 action 返回 400 BAD_ACTION"
else
  note FAIL "非法 action 返回 $CODE/$(field code)"; sed -n '1,8p' "$BODY"
fi
if { [ "$HAVE_BEFORE" = "1" ] && [ "$(entry_raw)" = "$RAW_BEFORE" ]; } || { [ "$HAVE_BEFORE" = "0" ] && ! entry_exists; }; then
  note PASS "非法 action 之后平台侧没变化（先判再写）"
else
  note FAIL "非法 action 改动了 $ENTRY_DESC"
fi

# ── 4. 写入段：本机已有登记项时跳过（那是用户的，测试不动）
LIVE="$PORT"   # 当前真有服务在监听的那个口，撤销段用它
if [ "$HAVE_BEFORE" = "1" ]; then
  note SKIP "本机已有 $ENTRY_DESC，跳过 enable / 漂移 / 撤销三段（不覆盖用户自己的登记）"
else
  WROTE=1
  api "$PORT" POST /api/desktop/autostart '{"action":"enable"}'
  if [ "$CODE" = "200" ] && entry_exists; then
    note PASS "POST enable 返回 200，且平台侧独立核对登记项已出现"
  else
    note FAIL "enable 后登记项没出现（HTTP $CODE）"; sed -n '1,8p' "$BODY"
  fi
  RAW="$(entry_raw)"
  if printf '%s' "$RAW" | grep -q -- "--port=$PORT"; then
    note PASS "平台侧原文里能看到 :$PORT（不是只看我们自己的返回）"
  else
    note FAIL "平台侧原文没有 --port=$PORT"; printf '%s\n' "$RAW" | sed -n '1,6p'
  fi
  if printf '%s' "$(norm "$RAW")" | grep -q -- "--rootdir=$(norm "$ROOT_SEEN")"; then
    note PASS "平台侧原文里的数据根与 payload.rootDir 一致"
  else
    note FAIL "平台侧数据根与 payload.rootDir 对不上"; printf '%s\n' "$RAW" | sed -n '1,6p'
  fi
  # 写完必须回读：Enable 返回 nil ≠ 登记真落上了（与 CLI 同一口径）
  api "$PORT" GET /api/desktop/autostart
  if [ "$(field data.registered)" = "true" ] && [ "$(field data.matches)" = "true" ]; then
    note PASS "enable 后 GET 报已登记，且与当前配置一致"
  else
    note FAIL "enable 后 GET registered=$(field data.registered) matches=$(field data.matches)"
  fi
  if [ "$(field data.staleExe)" = "false" ]; then
    note PASS "刚登记完不报「exe 已不在盘上」（登记的正是在跑这个进程的文件）"
  else
    note FAIL "刚登记完就 staleExe=true：判据取错了路径 —— 该判登记原文里的 exe，不是当前进程自己的"
  fi
  if [ "$(field data.canDisable)" = "true" ]; then
    note PASS "已登记时 canDisable=true（界面上那颗开关不能是死的）"
  else
    note FAIL "已登记却 canDisable=$(field data.canDisable)"
  fi
  if printf '%s' "$(field data.summary)" | grep -q '已登记'; then
    note PASS "summary 报已登记"
  else
    note FAIL "summary 没报已登记：$(field data.summary)"
  fi

  api "$PORT" POST /api/desktop/autostart '{"action":"enable"}'
  if [ "$CODE" = "200" ]; then
    note PASS "重复 enable 幂等（HTTP 面同样不报第二遍）"
  else
    note FAIL "重复 enable 返回 $CODE"; sed -n '1,8p' "$BODY"
  fi

  # ── 5. 漂移态：换端口重启**同一个数据根** → 库里那条还在，但它已不是「当前应为」。
  #      这一格是界面那句「点一下改回本机」的地基：matches 判错，点击就会去删而不是改。
  #      （造漂移只能靠重启：exe 正在被系统占用，删不掉也搬不走，而 staleExe 那一格
  #       在包测试里用真临时文件验过了，这里不必也不该去动它。）
  e2e_kill_port "$PORT"
  if ! e2e_assert_port_free "$PORT" 6; then
    note FAIL "第一个服务没退干净，漂移段跑不了（同数据根有单实例锁）"
  elif ! start_on "$PORT2" "$E2E_RUNDIR/server_desktop_autostart2.log"; then
    note FAIL "第二个服务（:$PORT2）起不来，漂移段没验"
    e2e_tail_log "$E2E_RUNDIR/server_desktop_autostart2.log" 15
  else
    note PASS "第二个服务在 :$PORT2 就绪（同一数据根、同一个 exe，只有端口变了）"
    LIVE="$PORT2"
    api "$PORT2" GET /api/desktop/autostart
    if [ "$(field data.registered)" = "true" ] && [ "$(field data.matches)" = "false" ]; then
      note PASS "换端口后 GET 报「已登记但与当前不一致」（漂移被读出来了）"
    else
      note FAIL "漂移没被读出：registered=$(field data.registered) matches=$(field data.matches)"
    fi
    # 库里那条确实是旧端口、而我们说的「当前应为」是新端口 —— 两条一起才排掉
    # 「两边都读成新值」这种假通过（那等于 matches 恒真）。
    if printf '%s' "$(entry_raw)" | grep -q -- "--port=$PORT"; then
      note PASS "平台侧原文仍是 :$PORT（旧值没被偷偷改写）"
    else
      note FAIL "平台侧原文里没有 :$PORT —— 库里那条已不是我们登记的那条了"
    fi
    if printf '%s' "$(field data.display)" | grep -q -- "--port=$PORT2"; then
      note PASS "display 报的是当前应为的那条（:$PORT2），旧值只由 registered/matches 说明"
    elif [ "$OS" = "darwin" ]; then
      note SKIP "darwin 的 display 按设计为空，漂移只由 matches 说明"
    else
      note FAIL "display 没报当前端口 :$PORT2：界面会把旧端口念成新端口 —— $(field data.display)"
    fi
    # 漂移态下撤销永远值得：不能因为「指向不对」就不让用户关掉
    api "$PORT2" POST /api/desktop/autostart '{"action":"disable"}'
    if [ "$CODE" = "200" ] && ! entry_exists; then
      note PASS "漂移态下 disable 仍能撤销（平台侧核对：登记项已消失）"
    else
      note FAIL "漂移态 disable 没撤销（HTTP $CODE）"
    fi
    api "$PORT2" GET /api/desktop/autostart
    if [ "$(field data.registered)" = "false" ] && [ "$(field data.canDisable)" = "false" ]; then
      note PASS "撤销后 GET 报未登记、canDisable 跟着变假（开关不会留在按得动的空档上）"
    else
      note FAIL "撤销后 GET registered=$(field data.registered) canDisable=$(field data.canDisable)"
    fi
  fi

  # ── 6. 未登记态：enable 是唯一能把它变成的样子，这里反过来验「没登记时开关可用」
  if ! e2e_port_in_use "$LIVE"; then
    # 漂移段为了换端口必须先把第一个服务杀掉；它没起来就没有可问的对象。
    # 这时候如实报 SKIP，别拿一份空响应去判 canEnable —— 那会红得像是产品的错。
    note SKIP "没有可问的服务（漂移段没跑完），未登记态那格改由包测试覆盖"
  else
    api "$LIVE" GET /api/desktop/autostart
    if [ "$(field data.canEnable)" = "true" ]; then
      note PASS "未登记 + 固定端口 + 真实 exe → canEnable=true"
    else
      note FAIL "未登记时 canEnable=$(field data.canEnable)（reason=$(field data.reason)）：界面会把开关灰掉，用户再也开不了"
    fi
    # 收尾：把套件自己写的那条清掉（漂移段通常已经清过，这里对「中途红」兜底）
    if entry_exists; then
      api "$LIVE" POST /api/desktop/autostart '{"action":"disable"}'
      if entry_exists; then
        note FAIL "收尾 disable 之后平台侧仍有登记项"
      else
        note PASS "收尾 disable 之后平台侧核对：登记项已消失"
      fi
    fi
  fi
  WROTE=0
fi

e2e_cleanup
if ! e2e_assert_port_free "$PORT"; then RC=2; fi
if ! e2e_assert_port_free "$PORT2"; then RC=2; fi
# ⚠️ 这条「不该留下登记项」的收尾只在**我们写过**的那条路上成立。
#    跳过写入段时盘上那条是用户自己启用的：把它算成失败已经是冤枉，
#    让 trap 顺手删掉更是灾难 —— 用户跑一次全量回归，开机自启就悄无声息地没了。
if [ "$HAVE_BEFORE" = "0" ] && entry_exists; then
  note FAIL "收尾时 $ENTRY_DESC 仍存在 —— 套件不该把登记项留给这台机器"
  WROTE=1   # 让 trap 再清一次
fi

e2e_report "desktop_autostart" "$RC" "$T0"
exit "$RC"
