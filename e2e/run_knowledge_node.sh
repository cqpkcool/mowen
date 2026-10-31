#!/usr/bin/env bash
# 一键验证：知识库节点在真产品链路上的两面——「检索块真的进了模型请求」与「向量库连不上就挡住生成」。
#
# 对应 docs/knowledge-base-embeddinggemma-qdrant.md 的 A4（e2e 那一半）与 §6 编号 26。
# 守护的硬指标（详见 verify_knowledge_node.js 头部注释，那里写了「为什么只有假模型的 dump 能证」）：
#   ready 段（真 gemma 引擎 + 真 Qdrant + 真 HTTP）
#     1) 出厂 knowledge-qa 画布形状（4 节点 / 恰一枚 knowledge），六格旋钮写进去读得回来
#     2) 首跑真入库真召回：知识节点 done、输出点名 zephyr.md 与那枚只有它有的数字
#     3) 模型请求里出现同一枚数字 + 资料编号 [#1] —— 这一条只有假模型能证
#     4) topK=1 时另外两篇的数字不许混进请求（过滤器按 kb_id 收窄，不是全库倒出）
#     5) 第二次同问不再重灌（懒索引看台账状态），且点数正好等于语料块数＝幂等
#     6) 零召回那一轮（拿 minScore=0.95 强制命中为空）判 done 不判 error，且「未召回到」那句同样进模型请求
#     7) 两格（数据目录/库名）都留空时走缺省：节点判 done，且推出来的库名落在**这一次服务**的
#        数据根工作区之下——这一格证的正是装配点那句 kbConf.WorkspaceRoot = config.Workspace()
#        有没有递；单测里那份 WorkspaceRoot 是夹具直接递的，漏递在单测面永远绿
#   upload 段（2026-10-10 新增：面板那条写侧，真 multipart + 直接量盘 + 真点数）
#     8) 开面板读数四格齐（exts/maxBytes/subDir/defaultSourcePath），缺省目录与节点那条链同一个出处
#     9) 两枚 .md → 回执逐枚点名 → 盘上真有 → 台账 +2 → Qdrant 点数 +2 → 最后检索得到、递进模型请求
#        （前两本替身测试 kb/upload_test.go 用替身向量库、handler 测试用替身 face，「面板灌进去的
#         篇数与节点检索到的篇数静默对不上」恰好落在两本的缝里，只有这一段合得上）
#    10) 同名再传＝updated=1 且台账与点数一字不涨、盘上仍两枚（不堆第二份向量）
#    11) 批里混一枚 .doc → 400 原话点名「整批退回（一份都没有写盘）」，**量盘**证明同批那枚合法的也没落
#    12) 零文件 → 400「没有收到任何文件」
#    13) 文件名带 ..\..\ → 净化后仍落在 kb-uploads/ 里，语料目录根与上一级都干干净净
#    14) 向量库地址覆写成没人听的那台 → 400「知识库当前不可用」且那一枚根本没写盘（Ready 排在写盘之前）
#    15) 两格留空 → 另起一条「库名＝那份目录」的台账，文件落在缺省目录下，没并进原来那条
#   chunks 段（2026-10-10 新增：块级写侧，真 gemma + 真 Qdrant + 真台账，专用「e2e块库」那条账）
#    24) 追加一块：回执 idx＝max+1、tags 原样带出、字数＝码点数；GET chunks 读回那块正文与 tags 逐字一致
#        （Tags 真落进 payload 这一层，#48 台账的替身向量库证不到）
#    25) 换正文编辑 → reembedded=true 且**全局点数不涨**（确定性 PointID 就地覆盖，邻居那块一字未动＝没重嵌整篇）
#    26) 只改标签编辑 → reembedded=false、点数不涨、正文保住（走 SetPointPayload 那一档）
#    27) 批量删 [T,T,T+1] → deleted=2（去重）、total 回到源块数、点数 −2、源块逐枚保住
#    28) 只给 docName 追加 → 建一篇 manual 篇（台账 manual 旗 + docCount+1 + 点数+1 + 那块 tags 读得回）
#    29) manual 免剪枝：再灌一枚源文件触发整目录重扫，手建篇连台账行带那一块一起活下来
#    30) 参数/归属闸在真链路上各归各档：空正文/没归属/缺 idx/负 idx/空 idxs→400，点名不到的篇→404，
#        越界块序号→400（Unavailable→400 而非 500）
#   ui 段（真浏览器：入口钮的显形与那张覆盖面板的几何）
#    16) 「入库」只在知识域那一行、真点得到；模型卡片那一行没有而「编辑」照旧在
#    17) 面板 absolute 出流：铺满 pane-canvas、中点回问命中自己、视口与侧栏一字未被挤窄
#    18) 三格初值取节点现值（不是台账也不是缺省）；accept 与两行提示逐字取自 GET 回包
#    19) 面板里选两枚 → 上传 → 「这次写下 2 份」+ 逐枚点名 + 表格「刚灌的这一份」旗 + 盘上 + 点数 +
#    20) Esc 只收这张面板（画布弹窗不许跟着关）；灌完节点 workConfig 一字未动（面板不回写）
#    21) 混批在界面上看得见退回原话，且盘上确实一份都没写
#   down 段（ai.kb.qdrantBaseUrl 指向一个没人听的端口，另起一张服务）
#    22) 知识节点 finish=error，文案是「连不上向量库 + 可能未启动 + 文档指路」那一句
#    23) 整条 run 判 error，且**一次模型都没叫**（A4 的承诺：绝不带着空召回继续生成）
#
# 用法：bash e2e/run_knowledge_node.sh
# 环境变量：
#   MOWEN_E2E_PORT     被测服务端口（默认 8700）
#   MOWEN_FAKE_PORT    假模型端口（默认 8701）
#   MOWEN_KB_PORT      down 段那个服务的端口（默认 8702）
#   MOWEN_KB_FAKE_PORT down 段假模型端口（默认 8703）
#   MOWEN_KB_DEAD_PORT 一个故意没人听的「向量库」端口（默认 8704；upload 段拿它证「没就位时一个字都不写」）
#   MOWEN_QDRANT_BASE  真 Qdrant 基址（默认 http://127.0.0.1:6333）
#   MOWEN_KB_MODEL_DIR 模型目录（默认 <仓库根>/.mowen/models/embeddinggemma-2）
#   MOWEN_E2E_BIN      待验证可执行文件（默认 ../server.exe）
#   MOWEN_CHROME       ui 段那台浏览器可执行文件（缺省按 harness.js 的常见位置探测）
#
# ⚠️ 前置四件，缺任何一件本套件**exit 2 并说明缺哪件**，绝不 skip：
#   ① $MOWEN_E2E_BIN 是 **CGO_ENABLED=1** 编的那份（知识节点会一路报「本二进制是 CGO_ENABLED=0 的
#      纯 Go 构建」，正例段全红——那是环境问题不是判据坏了，所以宁可 exit 2 也不给红）。
#      2026-10-09 起 build_desktop.bat 产出的就是这一份（`src/internal/app/desktop_cgo_fence_test.go`
#      四格钉着那一行），但**已存在的根 server.exe 要重跑脚本才会换**；交付包那份（pack_desktop.bat）
#      仍是纯 Go，R1 那一半待裁；
#   ② 本机 Qdrant 在 $MOWEN_QDRANT_BASE 应答（GET /readyz 通）；
#   ③ 模型目录里 model_q4.onnx(+_data) 与 tokenizer.json 在盘；
#   ④ ui 段起得来一台真浏览器（Chrome/Edge + e2e 那份 playwright-core）。这一件与全仓默认序列
#      同源，仍事前问一次的理由是：本套件的口径是「缺件 exit 2 并点名缺哪件」，而这一件缺了会红成
#      「入库入口不存在」——归因错位比多一个前置贵得多。
#   这也是它按独立套件跑（不进 run_all.sh 默认序列）的原因：名单里的理由就是这四件外部依赖，
#   见 src/internal/web/e2e_registry_fence_test.go 的 standaloneSuites。
#
# ⚠️ 端口刻意落在 87xx，不用本仓 e2e 惯用的 83xx：2026-10-09 实测本机自上次开机起把
#    8339~8538 整段列进了 Windows 保留区（`netsh int ipv4 show excludedportrange protocol=tcp`），
#    node/server 在其上 listen 直接 EACCES——**既有套件的 8399/8483 今天同样绑不上**，
#    这是环境换了，不是判据坏了。保留区随开机变，所以这里不写死一个「肯定没人占」的数，
#    而是取一段当前空闲且不在保留区里的；换了机器用上面五个变量整批挪。
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常或孤儿残留
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8700}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8701}"
KB_DOWN_PORT="${MOWEN_KB_PORT:-8702}"
KB_DOWN_FPORT="${MOWEN_KB_FAKE_PORT:-8703}"
DEAD_QDRANT_PORT="${MOWEN_KB_DEAD_PORT:-8704}"
QDRANT_BASE="${MOWEN_QDRANT_BASE:-http://127.0.0.1:6333}"
COLLECTION="mowen_kb_e2e_c600_o80"

DATA_DIR="$E2E_RUNDIR/.mowen-knowledge"
DOWN_DIR="$E2E_RUNDIR/.mowen-knowledge-down"
CORPUS="$E2E_RUNDIR/kb-corpus"
# ui 段专属的空语料目录（由 verify 脚本现清现建）。与 CORPUS 分开是必需的：upload 段把文件写进
# CORPUS/kb-uploads，而入库递归扫整目录——ui 段若也用 CORPUS，它那格「面板上传 2 枚 ⇒ 台账 +2」
# 会被 upload 段的残留顶成 +8，红在增量语义上、坏的是夹具共用的目录。
UI_CORPUS="$E2E_RUNDIR/kb-corpus-ui"
# 块级写段专属的空语料目录（由 verify 脚本现清现建）。与 CORPUS/UI_CORPUS 三份分开是必需的：
# 块级写段在一条**专用**台账「e2e块库」上跑增删改，它每条增量判据（+1 点 / 覆盖不涨 / −2 点）
# 都靠全局点数复算——若复用 CORPUS，它一开跑就会扫到 upload 段灌进 kb-uploads 的残留，源块数 T 变成
# 一个不确定的大数，而「邻居那块一字未动」比对的是它自己读回的 srcTexts（仍成立），但账看着乱。
# 独立一份空目录 = 源文档只有这一遍灌进去的那一篇，T 干净、判据好读。
CHUNKS_CORPUS="$E2E_RUNDIR/kb-corpus-chunks"
DUMP_READY="$E2E_RUNDIR/fake_kb_ready.jsonl"
DUMP_DOWN="$E2E_RUNDIR/fake_kb_down.jsonl"
# 指向**放模型文件的那一层**（gemma 的 resolveUnder 两种深度都认，这里取叶子目录，
# 好让下面那句前置检查与配置里写的值是同一个目录——检查的和使用的不是同一个，检查就成了摆设）。
MODEL_DIR="${MOWEN_KB_MODEL_DIR:-$E2E_ROOT/.mowen/models/embeddinggemma-2}"

e2e_init "knowledge_node" || exit 2
e2e_require_bin || exit 2

# ── 0. 三件前置，逐件验，缺哪件说哪件（都是「环境不配合」，不许伪装成断言失败，更不许 skip）
# 判 HTTP 200，与产品那侧 rest.probe 同一个口径：/readyz 的回体是纯文本，且措辞随版本变
# （本机 1.19.2 实测回的是「all shards are ready」）。按字面 grep "ok" 会把一台好库判成没起。
if [ "$(curl -s -m 3 --noproxy '*' -o /dev/null -w '%{http_code}' "$QDRANT_BASE/readyz")" != "200" ]; then
  echo "[e2e][FATAL] 本机 Qdrant 没在 $QDRANT_BASE 应答。先起它：cd $E2E_ROOT/.mowen/qdrant && ./qdrant.exe" >&2
  exit 2
fi
for f in model_q4.onnx model_q4.onnx_data tokenizer.json; do
  if [ ! -f "$MODEL_DIR/$f" ]; then
    echo "[e2e][FATAL] 模型文件缺失：$MODEL_DIR/$f（本套件的引擎是真推理，没有它就量不到正例）" >&2
    exit 2
  fi
done
# CGO 这一件没法事前问出来：--version 不带构建标签，二进制自己也不答。
# 真正的分岔在下面第 5 步——正例段红成「一片」且服务日志里有「纯 Go 构建」那一句时，
# 判环境不配合（exit 2）而不是判断言失败。改打包脚本的人看到的该是这一句，不是 8 条红。

# ── 1. 语料：三篇各一枚独有数字，两篇主题相近（近义顶位是这条链最难的一面，A3 里就漏在那儿）
# 先整目录清空再写这三篇。$E2E_RUNDIR 是**固定**的 .run（lib/harness.sh:46 就一个名字，不带时间戳），
# 跨次复用；upload 段会把 kb-uploads/ 写进 CORPUS 之下，而扫描器递归收目录——上一遍留下的那几枚上传文件
# 会混进这一遍的 ready 段，把「三块」判成「六块」。下面 2b 清 Qdrant 集合是同一个道理，唯独漏了盘上这一半：
# 集合删了、语料目录没删，症状是「点数正好翻倍」看着像幂等坏了，其实坏的是夹具初值。
rm -rf "$CORPUS" || exit 2
mkdir -p "$CORPUS" || exit 2
cat > "$CORPUS/zephyr.md" <<'EOF'
# 紫鸢号作业手册

紫鸢号是一艘近岸补给船，靠港补给时由大副盯单。

应急代码是 7143，只在船长离船时启用。启用后要当天报回岸基。
EOF
cat > "$CORPUS/orion.md" <<'EOF'
# 猎户座货舱规程

猎户座的货舱分四层，进舱前必须通风十分钟。

舱门密码是 8290，每季度换一次，换完由安全员在台账上手签。
EOF
cat > "$CORPUS/hatter.md" <<'EOF'
# 茶会席位办法

本所的茶会席位由抽签决定，抽签器是一只铜筒。

席位编号从 5501 起排，加席往后顺延，不改已发的号。
EOF

# ── 2. 两份 config.properties：一张好库、一张指向没人听的端口
# 数据根在 e2e_start_server 里显式递 --rootDir，配置文件就落在那一格里。
# 数据根同理是固定 .run 下的目录，跨次复用：upload 段那一格「两格留空」会把文件写进
# DATA_DIR/.mowen/workspace/kb-uploads 并灌进共享集合，下一遍 ready 段的缺省格就会读到残留
# （缺省库名跟着那份目录走，残留会让它不再是「0 篇」）。连同下面 2b 删集合一起，才凑齐一次干净的跑。
rm -rf "$DATA_DIR" "$DOWN_DIR" || exit 2
mkdir -p "$DATA_DIR/.mowen" "$DOWN_DIR/.mowen" || exit 2
win_model="$("$E2E_NODE_BIN" -e 'console.log(process.argv[1].replace(/[\\/]/g,"/"))' "$MODEL_DIR")"
win_corpus="$("$E2E_NODE_BIN" -e 'console.log(process.argv[1].replace(/[\\/]/g,"/"))' "$CORPUS")"
win_ui_corpus="$("$E2E_NODE_BIN" -e 'console.log(process.argv[1].replace(/[\\/]/g,"/"))' "$UI_CORPUS")"
win_chunks_corpus="$("$E2E_NODE_BIN" -e 'console.log(process.argv[1].replace(/[\\/]/g,"/"))' "$CHUNKS_CORPUS")"
# 缺省那一格（第 7 项）的靶子：config.Workspace() = <rootDir>/workspace，而 --rootDir 递的是
# $DATA_DIR/.mowen 那一层（见 lib/harness.sh 里那句 `set -- --rootDir="$dir/.mowen"`）。
# 少算这层 .mowen，前缀比对就永远对不上，报出来的红像「装配漏递」而坏的只是夹具路径。
win_workspace="$("$E2E_NODE_BIN" -e 'console.log(process.argv[1].replace(/[\\/]/g,"/"))' "$DATA_DIR/.mowen/workspace")"
for d in "$DATA_DIR" "$DOWN_DIR"; do
  {
    echo "ai.kb.modelDir=$win_model"
    echo "ai.kb.collection=$COLLECTION"
    # 出厂 minScore=0.7 在这里是干扰项：语料只有三块，判据要判的是「链路与过滤」，
    # 不是「出厂阈值卡得对不对」——与 A3 把阈值压到 0.01 同一口径，理由写在 §8.4。
    echo "ai.kb.defaultMinScore=0.01"
    # 这一族（文档/块/检索）一个字都不碰本机向量库进程，所以把「启动时自动拉起」关掉。
    # 不关的后果不是起两个进程（那份数据根刚被 rm -rf 过，盘上没有 qdrant.exe，实现类会直接拒），
    # 而是 down 段那一张服务每次启动都在日志里留一句「自动拉起本机向量库失败：…地址 127.0.0.1:8704」——
    # 那个端口是**故意**没人听的，可那句话读起来像缺陷。开机那一路另有判据：见 run_qdrant_admin.sh 第 10 段。
    echo "ai.kb.autoStart=false"
  } > "$d/.mowen/config.properties"
done
# 好库那张用出厂默认地址（就是 127.0.0.1:6333），只给坏库那张显式写死一个没人听的端口。
echo "ai.kb.qdrantBaseUrl=http://127.0.0.1:$DEAD_QDRANT_PORT" >> "$DOWN_DIR/.mowen/config.properties"

# ── 2b. 把本套件那个集合清空：点数判据（「库里正好 3 个点」）要的是**这一次**灌进去的量。
# worker 每次新建，台账（SQLite）因此天生是空的，但 Qdrant 那份集合是跨次残留的——
# 不清就有第二遍跑成 6 个点，判据红在「幂等」那条上，而坏的是夹具的初始状态。
# 名字带 e2e，与 A3 那个（mowen_kb_a3_*）、与用户自己在用的那个（ai.kb.collection 缺省）都不同名，
# 删的只是本套件的作业面。
echo "[e2e] 清空测试集合 $COLLECTION（跨次残留会让点数判据假红）"
curl -s -m 5 --noproxy '*' -X DELETE "$QDRANT_BASE/collections/$COLLECTION?wait=true" >/dev/null 2>&1
# 2026-10-12 ui 段那一条**一次性**集合（建 → 清空 → 当场删）：跑到一半断掉会在库里留一枚同名空集合，
# 下一遍「新建集合」拿到的就是 Qdrant 的 already-exists 400——红在夹具残留上，而看的像是新建那道闸坏了。
echo "[e2e] 顺手清掉 ui 段那枚一次性集合 mowen_kb_e2e_scratch（同上：残留会把新建判成闸坏了）"
curl -s -m 5 --noproxy '*' -X DELETE "$QDRANT_BASE/collections/mowen_kb_e2e_scratch?wait=true" >/dev/null 2>&1

T0=$(e2e_now)

# ── 3. ready 段：假模型 + 服务 + worker + 出厂画布
rm -f "$DUMP_READY" "$DUMP_DOWN"
e2e_start_fake "$E2E_HERE/fake_llm_kb.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_kb_ready.log" "$DUMP_READY" || exit 2
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_knowledge.log" || exit 2
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-kb")" || exit 2
RESET_RAW="$(curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$E2E_PORT/api/ai/workers/$WID/agentloop/reset" \
  -H 'Content-Type: application/json' -d '{"type":"knowledge-qa"}')"
if ! printf '%s' "$RESET_RAW" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{const o=JSON.parse(s);if(!o||o.ok===false)process.exit(1)}catch(e){process.exit(1)}})"; then
  echo "[e2e][FATAL] 重置为 knowledge-qa 出厂画布失败，原始响应：" >&2
  printf '%s\n' "$RESET_RAW" | head -c 600 >&2
  exit 2
fi

echo "[e2e] 运行验证脚本（ready 段）"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
MOWEN_KB_CORPUS="$win_corpus" MOWEN_KB_DUMP="$DUMP_READY" \
MOWEN_KB_QDRANT="$QDRANT_BASE" MOWEN_KB_COLLECTION="$COLLECTION" \
MOWEN_KB_WORKSPACE="$win_workspace" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_knowledge_node.js" "$WID" ready
RC=$?

# 正例段红成「一片」时先分清是不是构建标签的锅：那一句是产品码写死的（gemma/runner_nocgo.go），
# 直接抓服务日志。日志得现拉一次——抓取文件是启动时拼的那一份，本轮的报错还没进它。
if [ "$RC" != "0" ]; then
  e2e_pull_log "$(e2e_prod_log "$DATA_DIR")" "$E2E_RUNDIR/server_knowledge.log"
fi
if [ "$RC" != "0" ] && "$E2E_NODE_BIN" -e \
  'const fs=require("fs");const p=process.argv[1];if(!fs.existsSync(p))process.exit(0);process.exit(fs.readFileSync(p,"utf8").indexOf("纯 Go 构建")>=0?0:1)' \
  "$E2E_RUNDIR/server_knowledge.log"; then
  echo "[e2e][环境] 上面那句红来自构建标签：这份 $E2E_BIN 是 CGO_ENABLED=0 编的，知识库需要带 cgo 的那份。" >&2
  # 补救**不写**「CGO_ENABLED=1 go build -o ../server.exe」：那一行会绕过 -tags desktop,production
  # 与 -ldflags -H=windowsgui，把仓库根那份盖成一枚不带壳、且与交付包三方字节一致闸门对不上的 exe。
  # 两条正路：① 重跑 build_desktop.bat（它现在就是 CGO_ENABLED=1 那一份，见 desktop_cgo_fence_test.go），
  # ② 只验本套件时用 MOWEN_E2E_BIN 指到仓库外编出的那一份。
  echo "[e2e][环境] 二选一：① 先在窗口里退出应用，再重跑 build_desktop.bat（那份现在带 cgo）；" >&2
  echo "[e2e][环境]          ② 别覆盖仓库根那份，用 MOWEN_E2E_BIN=<仓库外的 cgo exe> 再跑本套件。" >&2
  RC=2
fi

# ── 3b. upload 段：面板那条写侧（真 multipart 打这张服务，量盘与量点数都在这台机器上）
#
# 为什么排在 ready 之后、down 之前：ready 段已经把三篇语料灌进「e2e手册」那条台账，
# upload 段的每一条增量判据（+2 篇 / +2 点 / 同名不涨）都是**在它之上**复算的，
# 于是这一段还顺带证了一件事——面板灌进去的那两篇与节点自己灌的那三篇进了同一条账。
# down 段用的是另一张服务（没人听的向量库），互不影响。
if [ "$RC" = "0" ]; then
  echo "[e2e] 运行验证脚本（upload 段：面板上传入库）"
  MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
  MOWEN_KB_CORPUS="$win_corpus" MOWEN_KB_DUMP="$DUMP_READY" \
  MOWEN_KB_QDRANT="$QDRANT_BASE" MOWEN_KB_COLLECTION="$COLLECTION" \
  MOWEN_KB_WORKSPACE="$win_workspace" \
  MOWEN_KB_DEAD_URL="http://127.0.0.1:$DEAD_QDRANT_PORT" \
  NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_knowledge_node.js" "$WID" upload
  RCU=$?
  [ "$RCU" != "0" ] && RC="$RCU"
fi

# ── 3b2. chunks 段：块级写侧（增删改块 + 批量删 + 标签 + manual 免剪枝）在真 gemma + 真 Qdrant 上走一遍
#
# 排在 upload 之后、ui 之前：这一段复用**同一张服务、同一个 worker**，只在自己的「e2e块库」台账上动手，
# 与 ready/upload 那条「e2e手册」分账。它是 #48 变异台账够不到的那一层——台账里 C/I 格用的是替身向量库
# + 替身嵌入引擎，而「Tags 真落进 payload 再读回」「编辑把 PointID 钉死成同一枚、邻居不动」
# 「manual 篇在真·整目录重扫后连块活下来」三件只有真库真引擎才量得到。缺件（CGO/Qdrant/模型）由
# 上面的前置闸门统一挡（本段不另问），红出来就是产品件。
if [ "$RC" = "0" ]; then
  echo "[e2e] 运行验证脚本（chunks 段：块级写侧）"
  MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
  MOWEN_KB_CORPUS="$win_corpus" MOWEN_KB_DUMP="$DUMP_READY" \
  MOWEN_KB_QDRANT="$QDRANT_BASE" MOWEN_KB_COLLECTION="$COLLECTION" \
  MOWEN_KB_WORKSPACE="$win_workspace" \
  MOWEN_KB_CHUNKS_CORPUS="$win_chunks_corpus" \
  NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_knowledge_node.js" "$WID" chunks
  RCCH=$?
  [ "$RCCH" != "0" ] && RC="$RCCH"
fi

# ── 3c. ui 段：真浏览器里那颗「入库」钮与那张覆盖面板
#
# 额外欠一件（Chrome + 那份 playwright-core）：与全仓默认序列的其它套件同源，但既然本套件
# 的口径是「缺件就 exit 2 说明缺哪件、绝不 skip、也绝不留一串看着像产品坏了的红」，这里事前问一次。
# 问的是 harness 自己那一份 resolveChrome + require，判据与套件用的是同一个（两套「找 Chrome」
# 迟早对不上，红出来的是错的归因）。
if [ "$RC" = "0" ]; then
  if ! NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" -e \
    'try { require(process.argv[1]).resolveChrome(); require("playwright-core"); } catch (e) { process.exit(1) }' \
    "$E2E_HERE/lib/harness.js" >/dev/null 2>&1; then
    echo "[e2e][FATAL] ui 段起不来浏览器：既需要 Chrome/Edge（可用 MOWEN_CHROME 指定绝对路径），" >&2
    echo "[e2e][FATAL]   也需要 e2e 那份 playwright-core（NODE_PATH=$E2E_NODE_MODULES）。" >&2
    echo "[e2e][FATAL]   这是环境缺件，不是入库入口坏了——缺件时绝不 skip，也不留红让人猜。" >&2
    e2e_cleanup
    exit 2
  fi
  echo "[e2e] 运行验证脚本（ui 段：入库按钮与覆盖面板）"
  MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
  MOWEN_KB_CORPUS="$win_corpus" \
  MOWEN_KB_UI_CORPUS="$win_ui_corpus" \
  MOWEN_KB_QDRANT="$QDRANT_BASE" MOWEN_KB_COLLECTION="$COLLECTION" \
  MOWEN_KB_WORKSPACE="$win_workspace" MOWEN_KB_UIFILES="$E2E_RUNDIR/kb-ui-files" \
  NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_knowledge_node.js" "$WID" ui
  RCC=$?
  [ "$RCC" != "0" ] && RC="$RCC"
fi

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

# ── 4. down 段：另起一张服务（向量库地址没人听），判「报错可见 + 一次模型都不叫」
if [ "$RC" = "0" ]; then
  e2e_start_fake "$E2E_HERE/fake_llm_kb.js" "$KB_DOWN_FPORT" "$E2E_RUNDIR/fake_kb_down.log" "$DUMP_DOWN" || exit 2
  e2e_start_server "$DOWN_DIR" "$KB_DOWN_PORT" "$E2E_RUNDIR/server_knowledge_down.log" || exit 2
  WID2="$(e2e_create_worker "$KB_DOWN_PORT" "$KB_DOWN_FPORT" "e2e-kb-down")" || exit 2
  curl -s -m 10 --noproxy '*' -X POST "http://127.0.0.1:$KB_DOWN_PORT/api/ai/workers/$WID2/agentloop/reset" \
    -H 'Content-Type: application/json' -d '{"type":"knowledge-qa"}' >/dev/null
  # 数据目录由 verify 脚本自己在 down 段开头 PUT 到节点上。两格有缺省之后这一步不再是
  # 「避开一句 fatal」的救命稻草（推不出工作目录才报死，这里推得出），而是把致命原因收窄成
  # 唯一一条：指着那份真有文件的语料，失败就只能出在向量库那一跳上。
  # 留着 CORPUS 还有一层：缺省会指向这张服务的空工作区，那条路上「入库成功、零篇、检索为空」
  # 与「连不上库」的报错文案不同，down 段要量的明确是后者。
  echo "[e2e] 运行验证脚本（down 段）"
  MOWEN_E2E_BASE="http://127.0.0.1:$KB_DOWN_PORT" \
  MOWEN_KB_CORPUS="$win_corpus" MOWEN_KB_DUMP="$DUMP_DOWN" \
  MOWEN_KB_QDRANT="$QDRANT_BASE" MOWEN_KB_COLLECTION="$COLLECTION" \
  NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_knowledge_node.js" "$WID2" down
  RC2=$?
  e2e_cleanup
  if ! e2e_assert_port_free "$KB_DOWN_PORT"; then RC2=2; fi
  if ! e2e_assert_port_free "$KB_DOWN_FPORT"; then RC2=2; fi
  [ "$RC2" != "0" ] && RC="$RC2"
fi

e2e_report "knowledge_node" "$RC" "$T0"
exit $RC
