#!/usr/bin/env bash
# 一键验证：Qdrant 管理这条链在**真进程 + 真浏览器**里成立 ——
# 读状态 → 由本程序真起一个本机向量库 → 集合表那四列读得回来 → 真收掉 →
# 那个地址被别人占着时既不起第二个实例、也不代停 →
# 以及**一次按钮都没按**的第二个服务：启动那一次自己把向量库拉起来了，且那一格从配置透到了回包。
#
# 对应 docs/knowledge-base-embeddinggemma-qdrant.md §8.10（面板那一路）与 §8.15（启动时自动拉起那一路）。
# 与同族另两本的分工（三处不重造同一判据）：
#   internal/kb/qdrant/local_test.go              实现类三条口径（假进程接缝：起来就退、杀完端口还在应答）
#   internal/web/static_qdrant_admin_fence_test.go 跨语言形状（键集合⇔取值键、面板 id、覆盖几何、动作发起面）
#   本套件                                        真那一份：86MB 的 exe 真被这枚二进制起来过，面板真画得出来
#
# 为什么这块非得有一套 e2e（围栏与单测都到位了还缺哪一层）：
#   1) **装配递没递到**只有真进程算数 —— 状态里的 exePath 落在这一次服务的数据根下，证的正是
#      impl.go 那句 kbConf.DataRoot = config.RootDir()。单测里那份 DataRoot 是夹具直接递的，漏递恒绿，
#      而静态围栏只能钉「那一行写没写」，钉不了「它生效」。
#   2) **端口那道闸的靶子是操作系统上的端口**：本机实测一份 0.0.0.0:6333 在听时，第二个实例仍能把
#      回环地址抢走。假接缝那格只能证「代码问了 portOpen」，证不了问对了地方。
#   3) **集合表那四列**经的是 result.config.params.vectors.size（§8.3 陷阱 2 的同族第二次栽）：
#      少一层 config 时解析不报错、维度安静留零值 —— 只有真 Qdrant 的回包能证「认对了」。
#   4) **前端是 go:embed 进二进制的**：菜单那一行与面板覆盖几何在「这一族编出的那份包」里发不发得出来，
#      curl 与源码文本都答不了。浏览器段还顺手数**真发出去的请求**，把「状态是纯读、动作只由用户发起」
#      从源码字符串级别的承诺换成网络级别的承诺。
#
# 用法：bash e2e/run_qdrant_admin.sh
# 环境变量：
#   MOWEN_QDRANT_PORT        被测服务端口（默认 8710；刻意落在 87xx —— 本机 83xx 整段在 Windows
#                            保留区里，`netsh int ipv4 show excludedportrange protocol=tcp` 量过）
#   MOWEN_QDRANT_BASE        这一段那个向量库实例的 REST 基址（默认 http://127.0.0.1:6345）
#                            —— **不是**产品缺省的 6333：本机 6333/6334 上跑着用户自己那一份（2026-10-09 实测
#                            占用），把前置写成「6333 必须空着」等于这套件在开发机上永远跑不了。换一口的代价
#                            是零：归属闸与端口闸问的都是**配置里那个口**，所以这一格反而顺带证了 portOpen
#                            没把 6333 写死。被测那一份实例靠 env 真绑到 6345（见下面那段 export 的理由）。
#   MOWEN_QDRANT_PORT2       第二个服务（第 9 段：启动时自动拉起）的端口，默认 $PORT+2
#                            —— 那一段起的是**另一个进程**：它的数据根里没有 ai.kb.autoStart 那把键，
#                            量的是出厂默认那一路自己走没走到（前九段全部走的是「用户按按钮」那一路）。
#   MOWEN_QDRANT_SRC         借本机那份现成部署的目录（默认 <仓库根>/.mowen/qdrant）：只借 qdrant.exe
#                            与 config/，storage/ 不借（空库才是确定的初始状态，跨次不残留点数与集合）
#   MOWEN_E2E_BIN            待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前置三件，缺任何一件本套件 exit 2 并说明缺哪件，绝不 skip、绝不给假红：
#   ① $MOWEN_QDRANT_SRC 里 qdrant.exe 与 config/config.yaml 在盘（这一族要**真起一次**，没 exe 就量不到）；
#   ② $MOWEN_QDRANT_BASE 那个口与它的 gRPC 邻口（+1）此刻没人应答 —— 正例段判的是「本程序拉起的那一个」，
#      口被占着时归属闸会让 owned 恒 false，那几格根本量不到，这不是可以忽略的环境差异；
#   ③ playwright-core + 本机 Chrome 可用（浏览器段的判据是「面板真的画出来了」，curl 替不了它）。
#
# ⚠️ 本套件会**真的**在这台机器上起停 qdrant.exe 进程（两次：按钮那一路一次、启动那一次自动拉起一次），
#    也会往 e2e 运行目录复制**两份** 86MB 的 exe（两个数据根各一份，路径推导是各自独立的判据）。
#    收尾保证：动作段结束后按端口收干净（那两个口都在 e2e 的端口账上），不留孤儿。
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常或孤儿残留
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

PORT="${MOWEN_QDRANT_PORT:-8710}"
FAKE_PORT_UNUSED=$((PORT + 1))   # worker 的模型地址只是存进配置，本套件一次都不问模型
# 第二个服务那一段（第 9 段：启动时自动拉起）用的 HTTP 口。它必须在**本套件那份端口账**里，
# 也不与上面两个撞：8710 是被测服务、8711 是那枚没问过的 fake、8712 才是第二个实例。
PORT2="${MOWEN_QDRANT_PORT2:-$((PORT + 2))}"
QB="${MOWEN_QDRANT_BASE:-http://127.0.0.1:6345}"
SRC="${MOWEN_QDRANT_SRC:-$E2E_ROOT/.mowen/qdrant}"
COLLECTION="mowen_kb_e2e_qa"
OTHER_COLLECTION="mowen_kb_e2e_other"
# 第三家：唯一塞着真点的那一个，专门给「点集合名 → 展开载荷」那一族当靶子（名字与
# verify_qdrant_admin.js 里那枚常量是一对，改一处必须改两处）。
PTS_COLLECTION="mowen_kb_e2e_pts"

DATA_DIR="$E2E_RUNDIR/.mowen-qdrant"
ROOT_ARG="$DATA_DIR/.mowen"
QDIR="$ROOT_ARG/qdrant"          # 实现类推出来的那个目录：<DataRoot>/qdrant
PROD_LOG="$ROOT_ARG/log/server.log"

# 端口号从基址里取；基址没写端口时补 6333 —— 这不是随手挑的数，是**照抄产品那侧的同一口径**
# （hostPortOf：`http://127.0.0.1` 这种写法 url.Parse 认、Qdrant 也连得上，但 Dial 会报 missing port，
# 所以实现类替它补默认 REST 口）。夹具补同一个数，两条链才对得到同一个端口上。
QPORT="$("$E2E_NODE_BIN" -e 'const u=new (require("url").URL)(process.argv[1]);console.log(u.port||"6333")' "$QB")"
QGRPC=$((QPORT + 1))   # Qdrant 的 gRPC 口出厂是 REST+1；env 那一路一起改掉，否则第二个实例会因抢不到 gRPC 而自己退

# 独立于产品回包的判据：直接问操作系统「现在有几个 qdrant.exe 在跑」，**按基线取差**。
# 基线那一格不是省事：本机 6333/6334 上通常跑着用户自己那一份（2026-10-09 第一版就是红在这里 ——
# 判据写的是「恰好 1 个」，实得 2 个，第二个是用户那份，与这条链毫无关系）。取差之后量的是
# 「本套件这一段里冒出来的那几个」，那才是这块面板的所作所为；而「谁在应答那个口」另有 PID 对账
# 那一格兜着（下面 started 段），两条各管一头：一条数进程，一条认归属。
qcount() {
  MSYS_NO_PATHCONV=1 tasklist /FI "IMAGENAME eq qdrant.exe" 2>/dev/null | grep -ci '^qdrant\.exe'
}
Q0=0
qdelta() { echo $(( $(qcount) - Q0 )); }

e2e_init "qdrant_admin" || exit 2
e2e_require_bin || exit 2

# ── 0. 前置逐件验（缺件是「环境不配合」，不许伪装成断言失败）
if [ ! -f "$SRC/qdrant.exe" ] || [ ! -f "$SRC/config/config.yaml" ]; then
  echo "[e2e][FATAL] 借不到本机那份 Qdrant 部署：$SRC/qdrant.exe 与 $SRC/config/config.yaml 要都在盘。" >&2
  echo "[e2e][FATAL] 换一处就导 MOWEN_QDRANT_SRC=<那份目录>。" >&2
  exit 2
fi
if e2e_port_in_use "$QPORT"; then
  echo "[e2e][FATAL] :$QPORT 已经有人在应答。" >&2
  echo "[e2e][FATAL] 正例段判的是「本程序拉起的那一个」——口被占着时归属闸会让 owned 恒 false，那几格根本量不到。" >&2
  echo "[e2e][FATAL] 换一口：MOWEN_QDRANT_BASE=http://127.0.0.1:<别的口>（gRPC 用那口+1，也要空着）。" >&2
  exit 2
fi
if e2e_port_in_use "$QGRPC"; then
  echo "[e2e][FATAL] gRPC 邻口 :$QGRPC 被占着 —— 那一发会让 Qdrant 自己退出，症状看着像「本程序的启动逻辑坏了」。" >&2
  echo "[e2e][FATAL] 换一个 REST 口（gRPC 跟着取那口+1）。" >&2
  exit 2
fi
if ! "$E2E_NODE_BIN" -e 'require("playwright-core")' >/dev/null 2>&1; then
  # 不给 NODE_PATH 会在这里就判成「模块找不到」，红了还像是面板坏了（与 run_tray.sh 同一条坑）
  echo "[e2e][FATAL] 找不到 playwright-core（NODE_PATH=$E2E_NODE_MODULES）。浏览器段没有它就量不到「画没画出来」。" >&2
  exit 2
fi

# 基线：此刻机器上已经在跑的 qdrant.exe 个数（多半是用户自己那一份，与本套件无关）。
# 必须在起服务之前取，且取的就是「什么都没有发生之前」那一眼。
Q0="$(qcount)"
echo "[e2e] 基线：本机上已有 ${Q0} 个 qdrant.exe 在跑（不由本套件负责，下面每一格都按差来量）"

# ── 1. staged 出一份「这一次服务名下」的部署：exe + config，storage 留空
# 为什么不能直接指用户那份现成的：实现类的路径是**派生量**（<DataRoot>/qdrant），要验的正是
# 那个推导接得上；把夹具指向别处就等于把被测那一句换掉了。
rm -rf "$QDIR" 2>/dev/null
mkdir -p "$QDIR" "$ROOT_ARG/log" || exit 2
cp -f "$SRC/qdrant.exe" "$QDIR/qdrant.exe" || exit 2
cp -rf "$SRC/config" "$QDIR/config" || exit 2
du_kb="$("$E2E_NODE_BIN" -e 'const fs=require("fs");console.log(Math.round(fs.statSync(process.argv[1]).size/1024))' "$QDIR/qdrant.exe")"
echo "[e2e] staged 部署：$QDIR（exe ${du_kb}KB + config/，storage 留空）"

# 两格配置各有分工：地址那一格把被测那一份实例钉到本套件选的那个空闲口（理由见文件头
# MOWEN_QDRANT_BASE 那一段）；集合名那一格决定面板上「知识库在用」那枚旗子落在哪一行 ——
# 夹具建的第二个集合故意不同名，于是「只有一行带旗」这条判据才不是恒真。
mkdir -p "$ROOT_ARG"
{
  echo "ai.kb.qdrantBaseUrl=$QB"
  echo "ai.kb.collection=$COLLECTION"
  # 这一段**必须**显式关掉启动时自动拉起（ai.kb.autoStart 出厂为真，2026-10-12 用户裁定）。
  # 不关的后果不是「多起一个进程」那么轻：本套件的判据形状是「按差数进程」+「down 段此刻没人应答」，
  # 而开机那一句会在服务一起来就把那份 exe 拉起 —— down 那一段立刻红，并把后面每一段级联跳掉
  #（run_mode 见到非零就置 RC，后面全是 `if [ "$RC" = "0" ]`）。那本台账量的本来就是**按钮**那一路，
  # 开机那一路另有第 9 段（第二个服务、那份配置里根本没有这把键）。
  echo "ai.kb.autoStart=false"
} > "$ROOT_ARG/config.properties"

T0=$(e2e_now)

# ── 2. 起服务（数据根显式递出）+ 一枚 worker（只为打开应用页）
# 这两发 export 是本套件能换口的唯一原因，两条实测结论都在文件里（.mowen/qdrant/config/config.yaml
# 自己的注释就写着「service.port 不认，REST 端口仍是默认 6333」）：
#   · 配置那一路改不了端口 ⇒ 只能走 env；本机 1.19.2 实测 QDRANT__SERVICE__HTTP_PORT=6345 真的
#     「Qdrant HTTP listening on 6345」（gRPC 同理，两个口都得让开）。
#   · env 能传到孩子那里靠的是产品那条链路**没有**设 cmd.Env（defaultProc 只设 Dir 与三路标准流）
#     ⇒ 继承服务进程的环境。所以这里 export 的位置必须在起服务之前，而不是起 qdrant 之前 ——
#     我们没有起 qdrant 的那只手，那正是这块面板要替用户做的事。
export QDRANT__SERVICE__HTTP_PORT="$QPORT" QDRANT__SERVICE__GRPC_PORT="$QGRPC"
e2e_start_server "$DATA_DIR" "$PORT" "$E2E_RUNDIR/server_qdrant.log" || exit 2
WID="$(e2e_create_worker "$PORT" "$FAKE_PORT_UNUSED" "e2e-qdrant")" || exit 2
# 把那两个口记进端口账：产品正常退出时会自己收掉孩子，但 e2e 收尾是按端口 taskkill /T /F，
# 那一发拿不到优雅关闭 ⇒ 万一正例段中途红，那份孩子会成孤儿留在机器上继续应答。
e2e_register "" "$QPORT"
e2e_register "" "$QGRPC"

# 一处红就整场红，但不许把已经定性的「环境异常 2」降级成「断言失败 1」：
# 2 与 1 的下游含义不同（2 = 这几格根本没量到，别当回归红去查产品）。
mark_fail() { [ "$RC" = "2" ] || RC=1; }

run_mode() {
  local mode="$1"; shift
  echo "[e2e] ── mode=$mode"
  MOWEN_E2E_BASE="http://127.0.0.1:${QADMIN_SUT_PORT:-$PORT}" MOWEN_QDRANT_BASE="$QB" \
  MOWEN_QDRANT_DIR="$QDIR" MOWEN_QDRANT_COLLECTION="$COLLECTION" \
  NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_qdrant_admin.js" "$mode" "$@"
  local rc=$?
  if [ "$rc" = "0" ]; then
    echo "[e2e] mode=$mode 全通过"
  elif [ "$rc" = "1" ]; then
    echo "[e2e] mode=$mode 有断言失败（详见上面 FAIL 行）"
  else
    echo "[e2e] mode=$mode 环境异常（退出码 $rc）"
  fi
  # 折叠进全局 RC：这里**不**用 `RC=${RC:-1}` 那种写法 —— RC 已经是 0 时那种展开等于 0，
  # 一条红会被静默吞掉（本仓 e2e 的惯例是退出码就是判决，吞红比假红更坏）。
  [ "$rc" != "0" ] && [ "$RC" != "2" ] && RC="$rc"
  return "$rc"
}

RC=0
# ── 3. 还没起的时候：读数必须一句人话，且 exePath 落在本套件那份数据根下（装配那一句的取证）
run_mode down

# ── 4. 真起一次：POST /start 同步返回动作之后的那一整包读数
run_mode started
if [ "$RC" = "0" ]; then
  code="$(curl -s -m 5 --noproxy '*' -o /dev/null -w '%{http_code}' "$QB/readyz")"
  if [ "$code" = "200" ]; then
    echo "[e2e] 旁证：$QB/readyz 回 200（产品说起来了，操作系统也认）"
  else
    echo "[e2e] 旁证失败：readyz 回 $code"; mark_fail
  fi
  n="$(qdelta)"
  if [ "$n" = "1" ]; then
    echo "[e2e] 旁证：基线之上多出的那一个 qdrant.exe 就是本套件那一次启动（恰 1 个）"
  else
    echo "[e2e] 旁证失败：本套件这一段让 qdrant.exe 增加了 $n 个，期望 1"; mark_fail
  fi
  # 归属那一格用 PID 对账：回包里的 pid 必须就是真在应答这个口的那个进程。
  # 这条比「数进程」硬 —— 它同时否掉了「端口是别人的、回包却报 owned=true」这一类说谎。
  QPID="$("$E2E_NODE_BIN" -e 'fetch(process.argv[1]+"/api/ai/qdrant/status").then(r=>r.json()).then(j=>console.log((j.data&&j.data.pid)||0)).catch(()=>console.log(0))' "http://127.0.0.1:$PORT")"
  LP="$(e2e_pids_on_port "$QPORT" | tr '
' ' ')"
  case " $LP" in
    *" $QPID "*) echo "[e2e] 旁证：应答 :$QPORT 的进程 PID 与回包一致（$QPID / 监听者 $LP）";;
    *) echo "[e2e] 旁证失败：回包 pid=$QPID 不在 :$QPORT 的监听者里（$LP）—— 归属在说谎"; mark_fail;;
  esac
fi

# ── 5. 夹具建三个集合（768 维那个是配置里在用的名字，另两家不是），并往第三家塞两条真点
# 面板没有建库入口（§9 拍掉的三面之一），所以这一步只能直连向量库自己发；
# 它不进产品那条链，只给下一段准备读数靶子。
# 为什么非得有真点（2026-10-12）：前两家一直是 0 点，于是「点数」那一列与统计卡片那枚读数只在 0 上
# 被测过 —— 写死 0 的实现照样全绿，那是退化夹具。载荷那一格更挑值：要一条比这一栏还宽的
# Windows 长路径与一段带真换行的正文，才量得出「排成多行、不横向滚」那句承诺。
# 点 id 用固定的 UUID：这一发重复跑是覆盖不是追加，计数恒为 2（跨次残留不会把判据漂走）。
if [ "$RC" = "0" ]; then
  curl -s -m 8 --noproxy '*' -X PUT "$QB/collections/$COLLECTION?wait=true" \
    -H 'Content-Type: application/json' -d '{"vectors":{"size":768,"distance":"Cosine"}}' >/dev/null
  curl -s -m 8 --noproxy '*' -X PUT "$QB/collections/$OTHER_COLLECTION?wait=true" \
    -H 'Content-Type: application/json' -d '{"vectors":{"size":4,"distance":"Cosine"}}' >/dev/null
  curl -s -m 8 --noproxy '*' -X PUT "$QB/collections/$PTS_COLLECTION?wait=true" \
    -H 'Content-Type: application/json' -d '{"vectors":{"size":4,"distance":"Cosine"}}' >/dev/null
  # ⚠️ 这段 JSON 必须**落文件**再 `--data-binary @`，不能当命令行参数递：本机是中文 Windows，
  # MSYS 把参数按 ANSI 码页（GBK）交给原生 curl，正文里的中文就成了非法 UTF-8 —— 服务端回
  # 「Format error in JSON body: invalid unicode code point」（实测在这一发上）。heredoc 走的是
  # bash 自己的 UTF-8 重定向，字节原样进文件；定界符带引号 ⇒ 反斜杠与 \$ 都不必再逃一层。
  cat > "$E2E_RUNDIR/pts_payload.json" <<'JSON'
{"points":[{"id":"11111111-1111-1111-1111-111111111111","vector":[0.1,0.2,0.3,0.4],"payload":{"kb_id":"kb-e2e-pts","doc_id":"d-e2e-pts","source_path":"D:\\dev\\gencode\\workspace\\agent\\grok\\mowen-go-v\\e2e\\.run\\kb-corpus\\zephyr-with-a-deliberately-long-file-name-for-wrapping.md","source_name":"zephyr-with-a-deliberately-long-file-name-for-wrapping.md","chunk_idx":0,"text":"# 紫鸢号作业手册\n\n应急代码是 7143，只在船长离船时启用。"}},{"id":"22222222-2222-2222-2222-222222222222","vector":[0.4,0.3,0.2,0.1],"payload":{"kb_id":"kb-e2e-pts","doc_id":"d-e2e-pts","source_name":"hatter.md","chunk_idx":1,"text":"席位编号从 5501 起排。"}}]}
JSON
  # 这一发不许吞回包：建集合那三发吞了也有 ledger 那格兜（点数/维度会报 0），但「写点」这一发
  # 一旦静默失败，症状是**后面整段浏览器判据按环境异常收队**，查的人只会看到一串没跑，看不到为什么。
  PTS_RES="$(curl -s -m 8 --noproxy '*' -X PUT "$QB/collections/$PTS_COLLECTION/points?wait=true" \
    -H 'Content-Type: application/json' --data-binary "@$E2E_RUNDIR/pts_payload.json")"
  case "$PTS_RES" in
    *'"status":"ok"'*) echo "[e2e] 夹具：两条真点写进 $PTS_COLLECTION";;
    *) echo "[e2e] 夹具失败：写点那一回包不是 ok —— $PTS_RES"; mark_fail;;
  esac
  run_mode ledger
fi

# ── 6. 浏览器段（库里正在应答、且是本程序起的）：几何、四列表格、只读不写、关闭两层各收各的
if [ "$RC" = "0" ]; then
  run_mode ui-owned "$WID"
fi

# ── 7. 重复启动：已经有一个本程序起的 ⇒ 拒，并把 PID 说给你看（不许沉默成功）
if [ "$RC" = "0" ]; then
  run_mode second-start
  n="$(qdelta)"
  [ "$n" = "1" ] || { echo "[e2e] 旁证失败：重复启动后本套件这一段有 $n 个 qdrant.exe（期望仍是 1，那一次拒绝必须真的没起孩子）"; mark_fail; }
fi

# ── 8. 真收掉：停完之后 owned/reachable 同批转 false，端口真的不再应答
if [ "$RC" = "0" ]; then
  run_mode stopped
  if e2e_port_in_use "$QPORT"; then
    echo "[e2e] 旁证失败：停止后 :$QPORT 仍在应答"; mark_fail
  else
    echo "[e2e] 旁证：:$QPORT 已不再应答"
  fi
  n="$(qdelta)"
  [ "$n" = "0" ] || { echo "[e2e] 旁证失败：停止后本套件这一段仍有 $n 个 qdrant.exe 没退"; mark_fail; }
fi

# ── 9. 启动那一次的「检测 → 自动拉起」（2026-10-12 用户裁定；旋钮 ai.kb.autoStart 出厂为真）
#
# 为什么非得再起第二个服务：这一条链的入口是 Build() 里那一句后台拉起，前面八段一次都没走到它
#（那几段量的全是「用户按按钮」那一路）。静态围栏能钉「impl.go 里有那一行」，kb 包的单测能钉
# 「三条闸判得对不对」，唯独「装配点真的调了它、且调得到那一份 86MB 的程序、而且没挡在开机路径上」
# 只有第二次启动算数 —— 与本套件文件头第 1 条（DataRoot 递没递到）同一个理由。
#
# 这一份数据根**故意不写** ai.kb.autoStart：让「界面上那一格读到 true」与「那份 exe 真被起来」
# 同时量的是出厂默认，而不是夹具自己把它打开。关掉的样子有对照：第 1 段那份配置显式写了 false，
# down 段那一格判的就是它一路透到回包（顺带证这把键真进了 userFileKeys、getter 真配上了）。
if [ "$RC" = "0" ]; then
  DATA_DIR2="$E2E_RUNDIR/.mowen-qdrant-boot"
  ROOT2="$DATA_DIR2/.mowen"
  QDIR2="$ROOT2/qdrant"
  PROD_LOG2="$ROOT2/log/server.log"
  # 前置两件：那个口必须空着（第 8 段那一次「停止」没收干净就没法归因），基线必须已经复原
  #（第 8 段那一次「停止」要是没真收掉孩子，下面数到的 1 个就不是本段冒出来的那一个）。
  # 但有界收尸窗口必须先给它：第 8 段那一次「停止」走的是产品自己的收回路径，而进程从进程表与
  # 端口表上消失是异步的（本机实测：收回发出去之后那几行还会留一会儿）。不等就直接判的话，
  # 上一个还没死透的会被算成 boot 段自己起的那一个 —— 症状是一句「增加了 2 个，期望 1」，
  # 看着像自动拉起起了两个实例，假红比不量更坏。
  for i in {1..20}; do
    if ! e2e_port_in_use "$QPORT" && [ "$(qdelta)" = "0" ]; then break; fi
    e2e_sleep_ms 500
  done
  if e2e_port_in_use "$QPORT"; then
    echo "[e2e][FATAL] :$QPORT 还有人在应答，第 8 段那一次停止没收干净 —— boot 段的「owned=true 是本程序拉起」就没法证。" >&2
    RC=2
  elif [ "$(qdelta)" != "0" ]; then
    echo "[e2e][FATAL] 基线之上还有 $(qdelta) 个 qdrant.exe 没退，boot 段数进程那一条会把它算成自己起的。" >&2
    RC=2
  else
    rm -rf "$QDIR2" 2>/dev/null
    mkdir -p "$QDIR2" "$ROOT2/log" || exit 2
    cp -f "$SRC/qdrant.exe" "$QDIR2/qdrant.exe" || exit 2
    cp -rf "$SRC/config" "$QDIR2/config" || exit 2
    {
      echo "ai.kb.qdrantBaseUrl=$QB"
      echo "ai.kb.collection=$COLLECTION"
    } > "$ROOT2/config.properties"
    export MOWEN_QDRANT_DIR2="$QDIR2"
    # 那两个 env 是第 2 段就 export 过的同一对（孩子的端口只认 env，见上面那段实测）。
    # 这里再写一遍是防有人日后把第 2 段那两行挪走 —— 服务进程的环境就是它孩子的环境，位置错了
    # 这一段的 exe 会去抢 6333，症状看着像「自动拉起把端口配错了」。
    export QDRANT__SERVICE__HTTP_PORT="$QPORT" QDRANT__SERVICE__GRPC_PORT="$QGRPC"
    if ! e2e_start_server "$DATA_DIR2" "$PORT2" "$E2E_RUNDIR/server_boot.log"; then
      echo "[e2e][FATAL] 第二个服务起不来（:$PORT2，数据根 $DATA_DIR2）—— boot 段那七格根本没量到。" >&2
      RC=2
    else
      # 等就绪：那一句后台拉起最多等 20 秒（实现类 startWait），而它是**和端口建立同时**跑的，
      # 所以 e2e_start_server 那道就绪闸过了之后这里还得自己等 —— 少等这一段就是把一次正常启动读成失败。
      # 上限给到 30 秒（比 startWait 宽），到点仍无人应答就按环境异常收，不许判成「自动拉起坏了」。
      bready=""
      for i in {1..60}; do
        bcode="$(curl -s -m 3 --noproxy '*' -o /dev/null -w '%{http_code}' "$QB/readyz")"
        [ "$bcode" = "200" ] && { bready=1; break; }
        e2e_sleep_ms 500
      done
      if [ ! "$bready" ]; then
        echo "[e2e][FATAL] 第二个服务起来 30 秒后 :$QPORT 仍无人应答（readyz 最后回 $bcode）。" >&2
        echo "[e2e][FATAL] 这一格没有替身：跳过它等于把「启动时自动检测并拉起」那句承诺判成通过。" >&2
        e2e_pull_log "$PROD_LOG2" "$E2E_RUNDIR/server_boot.log"
        e2e_tail_log "$E2E_RUNDIR/server_boot.log" 25
        RC=2
      else
        # 日志那一格是「启动时到底试没试过」唯一能被用户问到的东西：吞掉 error 的那一版在这里没痕迹。
        e2e_pull_log "$PROD_LOG2" "$E2E_RUNDIR/server_boot.log"
        if grep -q "已自动拉起本机向量库" "$E2E_RUNDIR/server_boot.log" 2>/dev/null; then
          echo "[e2e] 旁证：服务日志里有那句「已自动拉起本机向量库」（后台那一路真走到了，且把话说进了日志）"
        else
          echo "[e2e] 旁证失败：日志里没有那句「已自动拉起本机向量库」—— 起了进程却没记账，用户排查时问不到"
          grep -c "自动拉起" "$E2E_RUNDIR/server_boot.log" 2>/dev/null | sed 's/^/[e2e]   含「自动拉起」的行数: /'
          mark_fail
        fi
        if grep -q "自动拉起本机向量库失败\|不重复拉起\|不是本机回环\|已关掉自动拉起" "$E2E_RUNDIR/server_boot.log" 2>/dev/null; then
          echo "[e2e] 旁证失败：日志里同时出现了拒绝/跳过那几句之一（三条闸在这一段该全部放行）"
          mark_fail
        fi
        n="$(qdelta)"
        if [ "$n" = "1" ]; then
          echo "[e2e] 旁证：基线之上多出的那一个 qdrant.exe 就是启动那一次拉起的（恰 1 个，一次都不曾有人按按钮）"
        else
          echo "[e2e] 旁证失败：启动那一次让 qdrant.exe 增加了 $n 个，期望 1"; mark_fail
        fi
        # 归属对账（与第 4 段同一条尺子）：回包里的 pid 必须就是真在应答这个口的那个进程。
        BPID="$("$E2E_NODE_BIN" -e 'fetch(process.argv[1]+"/api/ai/qdrant/status").then(r=>r.json()).then(j=>console.log((j.data&&j.data.pid)||0)).catch(()=>console.log(0))' "http://127.0.0.1:$PORT2")"
        BJP="$(e2e_pids_on_port "$QPORT" | tr '
' ' ')"
        case " $BJP " in
          *" $BPID "*) echo "[e2e] 旁证：应答 :$QPORT 的进程 PID 与第二个服务的回包一致（$BPID / 监听者 $BJP）";;
          *) echo "[e2e] 旁证失败：回包 pid=$BPID 不在 :$QPORT 的监听者里（$BJP）—— 自动拉起报了别人的进程"; mark_fail;;
        esac
        QADMIN_SUT_PORT="$PORT2" run_mode boot
        QADMIN_SUT_PORT=""
        # ── 收尾：这一段把第二个服务**和它的孩子**都留在 :6345 上过活，而第 10 段那个 decoy 要绑的
        # 正是同一个口。不先收干净的话，症状是「decoy 起不来 ⇒ 整条按环境异常收」，看着像第 10 段坏了，
        # 实际是本段没收拾（第一轮就红在这里）。
        # 按端口杀带 /T：孩子挂在父亲名下，一次就连带收掉，不等 e2e_cleanup（那时第 10 段已经跑完了）。
        e2e_kill_port "$PORT2"
        bgone=""
        for i in {1..20}; do
          if ! e2e_port_in_use "$QPORT" && [ "$(qdelta)" = "0" ]; then bgone=1; break; fi
          e2e_sleep_ms 500
        done
        if [ ! "$bgone" ]; then
          echo "[e2e][FATAL] 第二个服务收掉 10 秒后 :$QPORT 仍在应答，或基线之上还剩 $(qdelta) 个 qdrant.exe。" >&2
          echo "[e2e][FATAL] 第 10 段起不了那份「别人的」decoy，硬跑只会给出「decoy 起不来」那条假的环境异常。" >&2
          RC=2
        fi
      fi
    fi
  fi
fi

# ── 10. 「那个地址属于别人」那一态：两半各配一个靶子，缺一半就少一条判据
#   10a 一个只答 503 的 decoy —— 量的是读数那一格（应答了但没就绪：reason 得点名 503），
#      以及代停 → 409 NOT_OURS 那一发；
#   10b 一份**真的 Qdrant**（本脚本直接拉起，一次都不经面板）—— 量的才是面板「向量服务」那一行那句
#      「运行中 + 不是本程序拉起」，加上那一枚起停合一的钮在浏览器里被映像名闸拒掉的那一发。
#   为什么 10a 替不了 10b（首轮就是红在这里）：decoy 让 reachable 恒 false，面板只会说「已停止」，
#   归属与应答那两半就被合并成了一句话 —— 而「分开说」正是这块面板承重的承诺，也是 portOpen
#   那道闸唯一的可见证据。
if [ "$RC" = "0" ]; then
  "$E2E_NODE_BIN" -e 'const h=require("http");const s=h.createServer((q,r)=>{r.writeHead(503,{"Content-Type":"text/plain"});r.end("decoy-not-qdrant")});s.listen(Number(process.argv[1]),"127.0.0.1",()=>console.log("decoy-on"));s.on("error",e=>{console.error("decoy:",e.message);process.exit(1)})' "$QPORT" \
    > "$E2E_RUNDIR/decoy_qdrant.log" 2>&1 &
  DECOY_PID=$!
  e2e_register "$DECOY_PID"
  ready=""
  for i in {1..20}; do
    grep -q decoy-on "$E2E_RUNDIR/decoy_qdrant.log" 2>/dev/null && { ready=1; break; }
    e2e_sleep_ms 250
  done
  if [ ! "$ready" ]; then
    echo "[e2e][FATAL] decoy 起在 :$QPORT 上没成功（多半是那个端口又被占了）。跳过外来进程那两格会给出假绿，所以整条按环境异常收。" >&2
    RC=2
  else
    run_mode foreign-get
    run_mode foreign-post
    n="$(qdelta)"
    [ "$n" = "0" ] || { echo "[e2e] 旁证失败：被占那一段里冒出了 $n 个 qdrant.exe —— 端口那道闸没拦住第二个实例"; mark_fail; }
    # decoy 由 node 起在后台，而 Git Bash 的 $! 是 MSYS 的号、不是 Windows 的 PID ——
    # 拿它 taskkill 会打到不存在的那一行上（本机实测过一次：报成功，端口照旧应答），
    # 所以收它只能用那条唯一可靠的口径：按端口反查再杀。
    e2e_kill_port "$QPORT"
    # decoy 收掉之后必须等那个口真的空下来，否则 10b 那份 Qdrant 会绑不上而自己退出，
    # 症状看着像「本程序的归属判据坏了」。
    gone=""
    for i in {1..20}; do
      e2e_port_in_use "$QPORT" || { gone=1; break; }
      e2e_sleep_ms 250
    done
    if [ ! "$gone" ]; then
      echo "[e2e][FATAL] decoy 收掉之后 :$QPORT 还在应答 —— 10b 起不了那份「别人那一个」，按环境异常收。" >&2
      RC=2
    else
      # ── 10b. 不经面板、由本脚本直接起一份真 Qdrant（孩子的爹是这个 shell，不是那枚二进制）
      # 环境变量早已在起服务之前 export 过（同一份 shell ⇒ 这一发也继承得到那两个口）。
      # 收尸靠端口账（第 2 段那两发 e2e_register）：Git Bash 的 $! 是 MSYS 的号、不是 Windows 的 PID，
      # 拿它去 taskkill 会打到不存在的那一行上（本机实测过一次：报了成功，端口照旧应答）。
      ( cd "$QDIR" && ./qdrant.exe ) > "$E2E_RUNDIR/foreign_qdrant.log" 2>&1 &
      fready=""
      for i in {1..40}; do
        fcode="$(curl -s -m 3 --noproxy '*' -o /dev/null -w '%{http_code}' "$QB/readyz")"
        [ "$fcode" = "200" ] && { fready=1; break; }
        e2e_sleep_ms 500
      done
      if [ ! "$fready" ]; then
        echo "[e2e][FATAL] 那份「别人的」Qdrant 没能在 :$QPORT 上就绪（readyz 最后回 $fcode，日志 $E2E_RUNDIR/foreign_qdrant.log）。" >&2
        echo "[e2e][FATAL] 这一格没有替身：跳过它就等于把「正在应答但不是本程序拉起」那句承诺判成通过。" >&2
        RC=2
      else
        QF="$(qdelta)"
        [ "$QF" = "1" ] || echo "[e2e][注意] 拉起那份「别人的」之后基线之上是 $QF 个（期望 1）—— 下面按同一个数对账，不改判据"
        run_mode ui-foreign "$WID"
        n="$(qdelta)"
        [ "$n" = "$QF" ] || { echo "[e2e] 旁证失败：面板那几下点击之后从 $QF 个变成了 $n 个 —— 它偷偷起了第二个实例"; mark_fail; }
        # 那份不是产品起的，就由起它的那只手收：按端口收（同一个 PID↔监听者对账口径）
        e2e_kill_port "$QPORT"
        e2e_sleep_ms 500
      fi
    fi
  fi
fi

e2e_cleanup
if ! e2e_assert_port_free "$PORT"; then RC=2; fi
if ! e2e_assert_port_free "$PORT2"; then RC=2; fi
if ! e2e_assert_port_free "$QPORT" 10; then RC=2; fi
n="$(qdelta)"
if [ "$n" != "0" ]; then
  echo "[e2e][FATAL] 收尾仍有本套件那 $n 个 qdrant.exe 在跑 —— 承诺是「孩子跟着父亲走」，这条不满足就按孤儿收。"
  RC=2
fi

# 红的时候先把手上这份服务日志拉出来看一眼：装配漏递、exe 找不到、归属闸的判断改动都只在这里说真话
if [ "$RC" != "0" ] && [ "$RC" != "1" ]; then
  e2e_pull_log "$PROD_LOG" "$E2E_RUNDIR/server_qdrant.log"
  e2e_tail_log "$E2E_RUNDIR/server_qdrant.log" 20
fi

e2e_report "qdrant_admin" "$RC" "$T0"
exit "$RC"
