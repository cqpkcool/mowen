#!/usr/bin/env bash
# 一键验证：能力自检结果里的「预览」那枚钮 —— 弹出式窗体里把 OCR 结果的 blocks[].rect 框在源图上。
#
# 守护的硬指标（详见 verify_cap_ocr_preview.js 头部注释）：
#   1) 真实入口一路走通：员工弹窗 →「能力」栏 →「工具测试…」→ 选中 image_ocr → 填 path → 执行
#   2) 点「预览」后弹出窗显形、源图真解码（naturalWidth>0），且**图被 CSS 缩过**（0.05<scale<0.99）——
#      图没缩小就是夹具退化，框与字本来就会重合，那一条判据是空的
#   3) 逐枚框的实际矩形 == rect × (clientWidth/naturalWidth)，误差 ≤1.5px，枚数与 blocks 相同
#   4) 「显形」一律用 elementFromPoint 中点回问（那枚钮自己、图中心落在窗内）——
#      rect 与 clientHeight 量不到遮挡，这条是本轮开头用户报「删除功能不起作用」那次的同款尺子
#   5) 层序零新增：overlay/frame/box 的 computed z-index 全是 auto，且预览窗挂在能力自检弹窗内部
#      （不是 body 那一层、也不在结果格里）——静态那一半由 static_ocr_preview_fence_test.go 钉
#   6) 三条收口各一格：再点一次 / ✕ / 点遮罩；Esc 先收预览、第二下才收宿主；点宿主 ✕ 时预览同批收掉
#   7) 失败结果（非图片 path）不留一枚能点的预览、弹出窗也收着且已清空
#   8) console.error = 0、pageerror = 0
#   本机没配 OCR 模型（或图上没认 out 字）时，几何那几格判「不适用」而不是 FAIL（E2E 三态口径 R-21）。
#
# 用法：bash e2e/run_cap_ocr_preview.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8482）
#   MOWEN_FAKE_PORT  假模型端口（默认 8483）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#   NODE_BIN / NODE_MODULES  managed node 与模块目录
#
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8482}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8483}"
DATA_DIR="$E2E_RUNDIR/.mowen-cap-ocr-preview"

e2e_init "cap-ocr-preview" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型（建 worker 要有 modelConfig.baseUrl；本轮不调模型，只调本地 OCR）
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_capocr.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_capocr.log" || exit 2

# ── 3. 建 worker（预览的取图通道按 worker 认工作目录，没有 id 就只能禁用）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-capocr")" || exit 2

# ── 4. OCR 夹具必须在盘上（它由 gen_fixture.js 用真浏览器现量产出，不在 git 索引里）
if [ ! -f "$E2E_HERE/../src/internal/engine/onnx/testdata/desktop_1080.png" ]; then
  echo "[e2e] 缺夹具 src/internal/engine/onnx/testdata/desktop_1080.png"
  echo "[e2e] 先生成： node src/internal/engine/onnx/testdata/gen_fixture.js"
  e2e_cleanup
  exit 2
fi

# ── 5. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_cap_ocr_preview.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "cap_ocr_preview" "$RC" "$T0"
exit $RC
