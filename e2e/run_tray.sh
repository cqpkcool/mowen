#!/usr/bin/env bash
# 一键验证：系统托盘这一族在**真进程**里成立（--tray 起服务 → 面板页发得出来 → 读的是现值）。
#
# 与同族的另两套的分工（三处不重造同一判据）：
#   run_autostart.sh           命令行面：--autostart 的三步登记动作
#   run_desktop_autostart.sh   HTTP 面：GET 纯读 / 端口取监听口 / 漂移态如实报
#   本套件                     托盘面：带 --tray 的进程还活着、面板页这一族发得出来、读得到现值
#
# 为什么这一族非得有一套 e2e（Go 侧已有 tray_cli_test.go 与 tray_cli_faces_test.go 两组接线围栏 + 面板三层围栏）：
#   1) 「降级不致命」只有在真进程里才算数 —— tray.Run 在测试里是**假的**（真机上它会挂一枚
#      图标、进消息循环，那是无界的）。这里跑真的那一条：图标真挂上、循环真跑起来。
#   2) 前端是 go:embed 进二进制的：/tray.html 能不能从**这一族的进程**里发出来，只有重构建
#      之后的真 HTTP 才答得出来（围栏比的是源码文本，不发请求）。
#   3) 面板页在真浏览器里读不读得出来，是 curl 答不了的下一层（见 verify_tray_panel.js 头部）。
#
# ⚠️ 本套件会在 Windows 上**真的**挂一枚 mowen 托盘图标，持续到有服务退干净为止。
#    这是 --tray 的设计行为，也是它唯一可验的形态；图标随进程消失（硬杀留下的残影由
#    资源管理器在下次划过时收掉）。跑本套件不会弄丢终端：待验的 exe 是 GUI 子系统，名下压根
#    没有控制台（2026-10-07 之前靠 GetConsoleWindow() 在 mintty / ConPTY 下返回 0 才没弄丢，
#    那套「藏控制台」的判据与动作已经整族删掉）。
#
# ⚠️ 写入段是**有条件执行**的：只在 TRAY_UI=1 且本机原本没有登记项时，才让面板页真点一次
#    （点完自己撤销）。那条已有的登记可能是用户自己启用的，测试无权覆盖。
#
# 自 #68 起托盘是「不写就开着」的，所以本套件的判据面要划清一条界限 —— 这条界限是实测出来的，
# 不是我挑的省事说法：
#   ✅ 判得出：这一族的进程真起得来、降级与故障那几句真话有没有说谎、面板页发得出来、读得到现值。
#   ❌ 判不出：「没写开关的那一次**真的**多出来一枚图标」—— 图标挂上时产品**一行日志都不写**，
#      优雅收尾那条「托盘已随宿主收尾」也到不了：e2e 只能按端口 taskkill /T /F（R2），
#      拿不到 SIGTERM。
#      ⇒ 少一枚图标与多一枚图标在这套件的输出里是同一个形状，写一条「没有『托盘不可用』」
#      去当默认的判据是一条**永远绿**的围栏（把默认改回关也照样绿）。那一格归 drive66 真机段。
#
# 用法：bash e2e/run_tray.sh
# 环境变量：
#   MOWEN_E2E_PORT    第一个服务端口（默认 8475）
#   MOWEN_E2E_PORT2   漂移段第二个服务端口（默认 8476）
#   MOWEN_E2E_BIN     待验证可执行文件（默认 ../server.exe）
#   TRAY_UI=1         放行面板页那一次真实点击（配合写入段的自撤销收尾）
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

PORT="${MOWEN_E2E_PORT:-8475}"
PORT2="${MOWEN_E2E_PORT2:-8476}"
DATA_DIR="$E2E_RUNDIR/.mowen-tray"
ROOT_ARG="$DATA_DIR/.mowen"
# PROD_LOG —— 产品自己那份日志。2026-10-07 起它是日志的**唯一**出口（exe 是 GUI 子系统，
# stdout 上只剩 panic），所以下面每一格日志判据读的都是它的一份快照，由 e2e_pull_log 拼进
# 各步自己的抓取文件里。本套件几次启动共用同一个数据根 ⇒ 也共用这一份文件；判据因此按
# 「谁该说这句话」而不是「谁写的这一行」来读，正面的那几句各步互不相同，负面的那几句
# （「本平台没有托盘形态」「托盘不可用」）在 Windows 上一步都不许出现，串味也只会把真失败
# 多报一次，不会把失败变成通过。
PROD_LOG="$ROOT_ARG/log/server.log"
DEFAULT_PORT=8080   # 出现在登记项里就是端口取错了（钉的必须是真正监听的那个）

e2e_init "tray" || exit 2
if [ ! -f "$E2E_BIN" ]; then
  echo "[e2e] 找不到可执行文件: $E2E_BIN"
  echo "[e2e] 先构建： cd src && go build -o ../server.exe ./cmd/server   （前端是 go:embed，改过 static/ 必须重构建）"
  exit 2
fi

RC=0
note() { printf '[tray] %s %s\n' "$1" "$2"; [ "$1" = "FAIL" ] && RC=1; return 0; }

OS="$(e2e_autostart_os)"
ENTRY_DESC="$(e2e_autostart_desc "$OS")"
entry_exists() { e2e_autostart_exists "$OS"; }
entry_raw()    { e2e_autostart_raw "$OS"; }

BODY="$E2E_RUNDIR/resp.json"
HFILE="$E2E_RUNDIR/resp.h"

# api <port> <method> <path> [jsonBody]：状态码进 $CODE，正文留在 $BODY
api() {
  local port="$1" method="$2" path="$3" data="${4:-}"
  CODE=$(curl -s -o "$BODY" -w '%{http_code}' -m 15 --noproxy '*' -X "$method" \
    "http://127.0.0.1:$port$path" ${data:+-H 'Content-Type: application/json' -d "$data"})
  return 0
}

# raw_get <port> <path> [额外 curl 参数...]：状态码进 $CODE，响应头留在 $HFILE、正文在 $BODY
raw_get() {
  local port="$1" path="$2"; shift 2
  CODE=$(curl -s -D "$HFILE" -o "$BODY" -w '%{http_code}' -m 15 --noproxy '*' "$@" \
    "http://127.0.0.1:$port$path")
  return 0
}

# hdr <名字> → 取响应头（去掉 CRLF；同名只取第一条）
hdr() { tr -d '\r' < "$HFILE" | grep -i "^$1:" | head -1 | sed 's/^[^:]*:[[:space:]]*//'; }

# field <点分路径>：缺失与 null 都打印空串（grep 分不清「没这个键」与「键在但值不对」）
field() {
  "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{let v=JSON.parse(s);for(const k of String(process.argv[1]).split('.')){if(v==null)break;v=v[k]}console.log(v==null?'':v)}catch(e){console.log('')}})" "$1" < "$BODY"
}

# log_has <pattern> <抓取文件> → 0 命中 / 1 不命中（-F：这些都是含方括号的固定串，别当正则）
# 判之前先把产品日志的现值拼进那个抓取文件：判据读的是**这一刻**的日志，而不是起进程那一刻的。
log_has() { e2e_pull_log "$PROD_LOG" "$2"; grep -qF -- "$1" "$2" 2>/dev/null; }

# start_on <port> <log> <额外参数...> —— 漂移段的第二个实例（e2e_start_server 的口是写死的那个）
#
# ⚠️ 根在这里自己递，不交给调用点：产品的缺省根钉在 exe 所在目录，少这一句它会写到
#    仓库根那一份 .mowen 上（和开发者的真数据同一份）。e2e 围栏按行判「起了 $E2E_BIN 的
#    命令必须带 --rootDir」，靠调用点传参的写法过不了那道判据，也不该过。
start_on() {
  local port="$1" log="$2"; shift 2
  local i
  e2e_require_free_port "$port" || return 2
  ( cd "$DATA_DIR" && export NO_PROXY="127.0.0.1,localhost" no_proxy="127.0.0.1,localhost" MOWEN_PORT="$port" \
      && exec "$E2E_BIN" --rootDir="$ROOT_ARG" "$@" > "$log.console" 2>&1 ) &
  e2e_register "$!" "$port"
  for i in {1..40}; do
    if curl -s -m 2 --noproxy '*' "http://127.0.0.1:$port/api/health" >/dev/null 2>&1; then
      e2e_pull_log "$PROD_LOG" "$log"
      return 0
    fi
    e2e_sleep_ms 500
  done
  e2e_pull_log "$PROD_LOG" "$log"   # 起不来时那一份 tail 靠它
  return 1
}

T0=$(e2e_now)
rm -rf "$DATA_DIR"
mkdir -p "$DATA_DIR" || { echo "[e2e] 建不出数据目录：$DATA_DIR"; exit 2; }

LOG1="$E2E_RUNDIR/server_tray.log"
LOG2="$E2E_RUNDIR/server_tray2.log"

# WROTE —— 本套件是否真的往登录项里写过：它是 trap 的唯一闸门（用户自己的登记绝不能被删）。
WROTE=0
guard_exit() {
  local rc=$?
  if [ "$WROTE" = "1" ]; then
    ( cd "$DATA_DIR" && NO_PROXY="127.0.0.1,localhost" "$E2E_BIN" --autostart=disable \
        --rootDir="$ROOT_ARG" ) >/dev/null 2>&1
  fi
  e2e_cleanup
  exit "$rc"
}
trap guard_exit EXIT

# ── 0. 参数面：非法取值必须**在起服务之前**就停住
# 这一格便宜，但它守的是「说错一个字母就把服务起起来」—— 而 --tray 起来之后是会挂图标、
# 会动登录项的那一族，宁可在参数上就挡住。
( cd "$DATA_DIR" && NO_PROXY="127.0.0.1,localhost" "$E2E_BIN" --tray=maybe --rootDir="$ROOT_ARG" ) \
  > "$E2E_RUNDIR/tray-badarg.log.console" 2>&1
BADRC=$?
if [ "$BADRC" != "0" ] && log_has "启动失败" "$E2E_RUNDIR/tray-badarg.log"; then
  note PASS "--tray=maybe 被拒（退出码 $BADRC，且说了为什么）"
else
  note FAIL "--tray=maybe 退出码 $BADRC 且没有一句「启动失败」（静默接受或静默退出）"
fi
if e2e_port_in_use "$PORT"; then
  note FAIL "参数被判非法之后端口仍被占 —— 拒绝之前已经把服务起起来了"
else
  note PASS "非法取值没顺手把服务起起来（端口 $PORT 仍空）"
fi

# ── 0b. 冒烟模式下 --tray 明说「不生效」：冒烟跑完就退，没有可驻留的图标
( cd "$DATA_DIR" && NO_PROXY="127.0.0.1,localhost" MOWEN_PORT="$PORT" \
    "$E2E_BIN" --smoke --tray --rootDir="$ROOT_ARG" ) > "$E2E_RUNDIR/tray-smoke.log.console" 2>&1
SMRC=$?
if log_has "--tray 在冒烟模式下不生效" "$E2E_RUNDIR/tray-smoke.log"; then
  note PASS "冒烟模式下明说 --tray 不生效（退出码 $SMRC 不在本格判定内）"
else
  note FAIL "冒烟模式收了 --tray 却没说它不生效（退出码 $SMRC）：说了不做比不说更坏"
  e2e_tail_log "$E2E_RUNDIR/tray-smoke.log" 12
fi

# ── 0c. --no-tray 那一面：明说不要图标的人，服务照常驻留，而且没人替他喊「本平台没有」
# 这一格判的是「关掉之后剩下什么」，**不**判「挂着的时候挂没挂上」（后者判不出，见文件头那段）。
# 它抓得到三类真缺陷：`--no-tray` 认不出（当成未知开关 → 整条路启动失败）、关掉之后仍去起
# 托盘（把用户的「不要」当耳旁风）、以及把「被明确关掉」报成「本平台没有托盘形态」。
LOG0C="$E2E_RUNDIR/server-notray.log"
if ! start_on "$PORT2" "$LOG0C" --no-tray; then
  note FAIL "--no-tray 的进程起不来或没 responding：纯后台那一条形状整条断了"
  e2e_tail_log "$LOG0C" 20
else
  note PASS "--no-tray 的进程起来了并 responding（: $PORT2）"
  if log_has "本平台没有托盘形态" "$LOG0C"; then
    note FAIL "明说 --no-tray 却被告知「本平台没有托盘形态」：把用户的取舍说成了平台的限制"
  fi
  if log_has "托盘不可用" "$LOG0C"; then
    note FAIL "--no-tray 还去起托盘（「托盘不可用」只有起过之后才可能说得出）"
  fi
  # 图标只是这族的一面；自启的读数长在 HTTP 面上，跟图标在不在无关 —— 关掉一面不该带走另一面。
  api "$PORT2" GET /api/desktop/autostart
  if [ "$CODE" = "200" ]; then
    note PASS "没有图标时 GET /api/desktop/autostart 照样读得出（$CODE）"
  else
    note FAIL "没有图标时 GET /api/desktop/autostart → $CODE：主界面菜单上那一格会空掉"
  fi
fi
e2e_kill_port "$PORT2"
if ! e2e_assert_port_free "$PORT2" 6; then
  echo "[e2e] --no-tray 那一格没把端口让出来，后面的第二个实例起不来"
  exit 2
fi

# ── 1. 起服务：这一条真的挂图标、真的进消息循环
e2e_start_server "$DATA_DIR" "$PORT" "$LOG1" --tray --rootDir="$ROOT_ARG" || {
  echo "[e2e] 带 --tray 的服务起不来，看日志尾部："
  e2e_tail_log "$LOG1" 25
  exit 2
}
note PASS "带 --tray 的进程起来了并 responding（: $PORT）"

# 降级只该在真降级时出现。这三条 WARN/INFO 都在**产品代码**里，任何一条落下都是真坏了。
if log_has "托盘不可用" "$LOG1"; then
  note FAIL "日志里出现「托盘不可用」—— Windows 上这一格本该有图标，真降级了（看下面几行）"
  grep -F "托盘" "$LOG1" | tail -4 | sed 's/^/[tray]   /'
else
  note PASS "没有「托盘不可用」：消息循环真跑起来了"
fi
if log_has "状态面板暂时起不来" "$LOG1"; then
  note FAIL "面板窗口起不来：这台机器上找不出浏览器，托盘那一行「状态面板」是死的"
else
  note PASS "浏览器找得出来（面板那一行按得动）"
fi
if [ "$OS" = "windows" ]; then
  if log_has "本平台没有托盘形态" "$LOG1"; then
    note FAIL "Windows 上报了「本平台没有托盘形态」—— 构建标签或 Supported() 判错了"
  else
    note PASS "Windows 上没走「无托盘形态」那条降级"
  fi
else
  if log_has "本平台没有托盘形态" "$LOG1"; then
    note PASS "非 Windows（$OS）按设计降级，服务照常在跑"
  else
    note FAIL "非 Windows 上既没挂上图标、也没说「本平台没有托盘形态」（静默）"
  fi
fi

# ── 2. 面板页真的从**这一族的进程**里发出来（go:embed + StaticHandler 兜底那条路）
raw_get "$PORT" /tray.html
CT="$(hdr Content-Type)"
if [ "$CODE" = "200" ] && printf '%s' "$CT" | grep -qi 'text/html'; then
  note PASS "GET /tray.html → 200 text/html"
else
  note FAIL "GET /tray.html → $CODE / $CT（面板窗口会是一片「无法访问」）"
fi
if grep -qF 'id="asBtn"' "$BODY" && grep -qF 'mowen 状态面板' "$BODY"; then
  note PASS "发回来的是面板这一页（有按钮、标题对）"
else
  note FAIL "正文里认不出面板页的标题或按钮"
fi
# SPA 回退的反证：/tray.html 若走到 index.html 那一支，浏览器里看到的是整套主界面 ——
# 它一样能显示点什么，所以只能按「主界面独有的 id」来判。
if grep -qF 'tsMenuBtn' "$BODY"; then
  note FAIL "发回来的是 index.html（SPA 回退把面板页盖掉了）"
else
  note PASS "不是 index.html 的回退（主界面那个菜单 id 不在正文里）"
fi
# 缓存契约：面板窗口是被托盘反复唤起的，第二次必须走 304 而不是整页重传
ETAG="$(hdr ETag)"
raw_get "$PORT" /tray.html -H "If-None-Match: $ETAG"
if [ -n "$ETAG" ] && [ "$CODE" = "304" ]; then
  note PASS "带 ETag 回来 → 304（$ETAG）"
else
  note FAIL "ETag=[$ETAG] 二次请求 $CODE（应为 304）"
fi

# ── 3. 面板页要的那两条读数，从这个 origin 拿得到
api "$PORT" GET /api/health
if [ "$CODE" = "200" ] && [ "$(field ok)" = "true" ]; then
  note PASS "GET /api/health → ok:true（面板的包络解得开）"
else
  note FAIL "GET /api/health → $CODE"; sed -n '1,6p' "$BODY"
fi
W="$(field data.workers)"
if printf '%s' "$W" | grep -qE '^[0-9]+$'; then
  note PASS "health.workers 是数字（$W）—— 面板那一格不会念出 undefined"
else
  note FAIL "health.workers=[$W] 不是数字：面板上会写「undefined 个」"
fi
if printf '%s' "$(field data.rootDir)" | grep -qiE '^[a-z]:[/\\]|^[/\\\\]'; then
  note PASS "health.rootDir 是绝对路径"
else
  note FAIL "health.rootDir 不是绝对路径：$(field data.rootDir)"
fi

api "$PORT" GET /api/desktop/autostart
if [ "$CODE" != "200" ]; then
  note FAIL "GET /api/desktop/autostart → $CODE（面板整段读不出来）"; sed -n '1,6p' "$BODY"
else
  note PASS "GET /api/desktop/autostart → 200"
  if [ "$(field data.platform)" = "$OS" ]; then
    note PASS "payload.platform = 本机（$(field data.platform)）"
  else
    note FAIL "payload.platform=$(field data.platform)，本机是 $OS"
  fi
  # 面板画的四种状态全靠这几个旗子；任一键缺席 = 那一格静默不出现（不是报错）
  for k in supported canEnable canDisable registered matches staleExe; do
    V="$(field "data.$k")"
    if [ "$V" = "true" ] || [ "$V" = "false" ]; then
      note PASS "旗子 $k 在回包里（$V）"
    else
      note FAIL "旗子 $k 缺席或不是布尔（[$V]）：面板的动词判据会算错"
    fi
  done
  if printf '%s' "$(field data.location)" | grep -q .; then
    note PASS "location 非空（用户看得到这条写在哪里）"
  else
    note FAIL "location 为空：面板只能盲点"
  fi
  # 端口钉的是这一族的监听口。取成默认口 = 开机起在没人听的地址上。
  if [ "$(field data.port)" = "$PORT" ]; then
    note PASS "payload.port = 真正监听的 :$PORT"
  else
    note FAIL "payload.port=$(field data.port)（应为 $PORT）"
  fi
  if printf '%s' "$(field data.display)$(field data.summary)$(entry_raw)" | grep -q -- "--port=$DEFAULT_PORT"; then
    note FAIL "出现了默认口 :$DEFAULT_PORT"
  else
    note PASS "没有 :$DEFAULT_PORT 污染"
  fi
fi

# ── 4. GET 是纯读：连打三次，平台侧那颗字节都没动
HAVE_BEFORE=0; entry_exists && HAVE_BEFORE=1
RAW_BEFORE="$(entry_raw)"
for _i in 1 2 3; do api "$PORT" GET /api/desktop/autostart; done
if { [ "$HAVE_BEFORE" = "0" ] && ! entry_exists; } || { [ "$HAVE_BEFORE" = "1" ] && [ "$(entry_raw)" = "$RAW_BEFORE" ]; }; then
  note PASS "面板的读路径不写登录项（平台侧独立核对）"
else
  note FAIL "读登录项改动了 $ENTRY_DESC"
fi

# ── 5. 真浏览器里渲染这一页（curl 答不了的下一层）
UI_ALLOW=0
if [ "${TRAY_UI:-0}" = "1" ] && [ "$HAVE_BEFORE" = "0" ]; then
  UI_ALLOW=1
  WROTE=1   # 面板页那一次点击真会写：中途红也要靠 trap 收尾
  note PASS "TRAY_UI=1 且本机原本无登记项 → 放行那一次真实点击"
elif [ "${TRAY_UI:-0}" = "1" ]; then
  note SKIP "TRAY_UI=1 但本机已有 $ENTRY_DESC：不替用户点他的登记，只跑只读段"
else
  note SKIP "只读段（要验那一次点击：TRAY_UI=1 bash e2e/run_tray.sh）"
fi
# 按钮上该出现哪个动词，由**这一侧独立推一次**（读回包的旗子），再与页面上真画出来的那句比：
# 两边都从同一份旗子出发，但一个在 bash 里推、一个在浏览器里推 —— 只有页内侧算错时才红。
R1="$(field data.registered)"; M1="$(field data.matches)"
if [ "$R1" = "true" ] && [ "$M1" = "true" ]; then
  EXPECT_LABEL='关闭开机自启'
elif [ "$R1" = "true" ]; then
  EXPECT_LABEL='改为指向本机这套'
else
  EXPECT_LABEL='开启开机自启'
fi
note PASS "旗子推得出动词（registered=$R1 matches=$M1 → $EXPECT_LABEL）"
# playwright-core 装在仓库外（E2E_NODE_MODULES），harness.js 是裸 require —— 不给 NODE_PATH
# 会一路找不到模块，红了还像是面板页坏了。
MOWEN_E2E_BASE="http://127.0.0.1:$PORT" NODE_PATH="$E2E_NODE_MODULES" \
  "$E2E_NODE_BIN" "$E2E_HERE/verify_tray_panel.js" "$UI_ALLOW" "$EXPECT_LABEL"
JRC=$?
if [ "$JRC" = "0" ]; then
  note PASS "面板页在真浏览器里读得到、动词对、且没夹带写入"
else
  note FAIL "面板页浏览器段失败（退出码 $JRC，详见上面 RESULT 汇总）"
fi
# 面板页若真点过，收尾必须回到未登记（它自己撤销了；这条是反证，不是兜底）
if [ "$UI_ALLOW" = "1" ] && entry_exists; then
  note FAIL "面板页点完一轮之后 $ENTRY_DESC 仍在 —— 那一次点击没能撤销自己"
fi

# ── 6. 第二个 --tray 实例：同数据根换个端口再起一次，图标照样挂得上、这一页照样读得出
# 为什么这一格归本套件：**登录项漂移**那一对旗子（registered:true / matches:false）连同它的
#   display、撤销，都在 run_desktop_autostart.sh 里钉死了，两条路用的是同一份 Judge —— 在这里
#   重抄一遍只会分叉，而且要造漂移就得先自己登记一次，那是拿写入段的副作用去喂另一套的判据。
#   这一族独有的问题是图标与消息循环：它们由**每一个** --tray 进程各自挂一次，而「第二个进程」
#   恰是用户最可能遇到的那一种（上一次开机起在了别的端口上，他又手动启了一次）。
e2e_kill_port "$PORT"
if ! e2e_assert_port_free "$PORT" 6; then
  note FAIL "第一个服务没退干净，第二个 --tray 实例起不来（同数据根有单实例锁）"
elif ! start_on "$PORT2" "$LOG2" --tray; then
  note FAIL "第二个带 --tray 的服务（:$PORT2）起不来"
  e2e_tail_log "$LOG2" 15
else
  note PASS "第二个 --tray 实例在 :$PORT2 就绪（同数据根、同一个 exe，只有端口变了）"
  if log_has "托盘不可用" "$LOG2"; then
    note FAIL "第二个实例的托盘不可用：同数据根再起一次就挂不上图标"
  else
    note PASS "第二个实例的图标也挂上了（--tray 不是只对首个进程成立）"
  fi
  if log_has "本平台没有托盘形态" "$LOG2"; then
    note FAIL "第二个实例说「本平台没有托盘形态」（首个实例却挂上了）：判据在两次启动之间变了"
  fi
  # 现值按同一套旗子再推一次动词；这一页在新 origin 上必须自己读出「地址是 :$PORT2」。
  api "$PORT2" GET /api/desktop/autostart
  R2="$(field data.registered)"; M2="$(field data.matches)"
  if [ "$R2" = "true" ] && [ "$M2" = "true" ]; then
    EXP2='关闭开机自启'
  elif [ "$R2" = "true" ]; then
    EXP2='改为指向本机这套'
  else
    EXP2='开启开机自启'
  fi
  if [ -n "$R2" ] && [ -n "$M2" ]; then
    note PASS "第二实例的旗子读得出（registered=$R2 matches=$M2 → $EXP2）"
  else
    note FAIL "第二实例的旗子读不出（registered=[$R2] matches=[$M2]）"
  fi
  MOWEN_E2E_BASE="http://127.0.0.1:$PORT2" NODE_PATH="$E2E_NODE_MODULES" \
    "$E2E_NODE_BIN" "$E2E_HERE/verify_tray_panel.js" 0 "$EXP2"
  J2=$?
  if [ "$J2" = "0" ]; then
    note PASS "这一页在第二个实例上照样读得出、画得对（地址行跟着 origin 走）"
  else
    note FAIL "第二个实例上面板页失败（退出码 $J2）"
  fi
fi

# ── 收尾
e2e_cleanup
if ! e2e_assert_port_free "$PORT"; then RC=2; fi
if ! e2e_assert_port_free "$PORT2"; then RC=2; fi
# 只有我们写过时这条才成立：跳过写入段时盘上那条是用户自己启用的。
if [ "$HAVE_BEFORE" = "0" ] && entry_exists; then
  note FAIL "收尾时 $ENTRY_DESC 仍存在 —— 套件不该把指向临时构建的登记留给这台机器"
  WROTE=1
fi

e2e_report "tray" "$RC" "$T0"
exit "$RC"
