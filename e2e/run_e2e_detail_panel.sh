#!/usr/bin/env bash
# 一键验证：E2E 测试节点的「工具活动 / 为什么没测」在真浏览器详情面板里看得见（缺陷③ 的验收）。
#
# 守护的硬指标（详见 verify_e2e_detail_panel.js 头部注释）：
#   1) e2e-test 出厂画布跑一轮纯对话：撞 A 闸门判 **skipped（不适用）** 直接收口，
#      整轮 model 只执行 1 次、e2e 只执行 1 次（工作量上界；回炉那一版曾烧 14 次模型调用）；
#      闸门不发 LLM（responseJson.skippedBeforeModel + requestJson 恒空）
#   2) e2e nodeRun 要落 responseJson{skippedBeforeModel,skipReason,artifacts}
#   3) 节点执行明细弹窗真渲染出「待测产物清单」小节 + 空态文案 +「未发起测试」一行，
#      且那一行的值逐字等于 API 的 skipReason（修前这两个 JSON 恒空 ⇒ 整节根本不出现）；
#      判定徽章是「⚠ 不适用」而不是「✗ 不通过」，且没有「发现的问题」小节
#   4) 下游「测试收敛」分支节点：nodeRun.responseJson 落 {noModel,nextName,nextType,rules[],signals{}}，
#      rules 是**整张**规则清单（state=hit/miss/unreached，按出边 seq）；理由三态化（不出现 .pass=<bool>）；
#      真 DOM 里给到「本节点不调用模型」自证一行、走向显示节点名（不再是 ln-… 裸 ID）、
#      「评估依据」小节列出每条规则的求值状态（2026-09-23 用户截图问「分支节点是否调用模型」的验收）
#
# 用法：bash e2e/run_e2e_detail_panel.sh
# 环境变量：
#   MOWEN_E2E_PORT   测试服务端口（默认 8413）
#   MOWEN_FAKE_PORT  假模型端口（默认 8412）
#   MOWEN_E2E_BIN    待验证可执行文件（默认 ../server.exe）
#
# ⚠️ 前端是 go:embed 进二进制的：改过 static/ 下任何文件后必须先重新构建再跑本套件。
# 退出码：0=全通过 · 1=断言失败 · 2=环境/脚本异常
# shellcheck source=lib/harness.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -W 2>/dev/null || pwd)/lib/harness.sh"

E2E_PORT="${MOWEN_E2E_PORT:-8413}"
E2E_FPORT="${MOWEN_FAKE_PORT:-8412}"
DATA_DIR="$E2E_RUNDIR/.mowen-e2e-detail-panel"

e2e_init "e2e_detail_panel" || exit 2
e2e_require_bin || exit 2

T0=$(e2e_now)

# ── 1. 假模型：不回 tool_calls，正是「纯对话 ⇒ A 闸门」这条路径的前提
e2e_start_fake "$E2E_HERE/fake_llm.js" "$E2E_FPORT" "$E2E_RUNDIR/fake_llm_detail_panel.log" 200 4 || exit 2

# ── 2. 被测服务
e2e_start_server "$DATA_DIR" "$E2E_PORT" "$E2E_RUNDIR/server_e2e_detail_panel.log" || exit 2

# ── 3. 建 worker，并把画布换成 e2e-test 出厂模板（model→branch{无工具}→e2e→branch2{fail→model / skip→end}）
WID="$(e2e_create_worker "$E2E_PORT" "$E2E_FPORT" "e2e-detail")" || exit 2
RESET="$(curl -s -m 15 --noproxy '*' -X POST \
  "http://127.0.0.1:$E2E_PORT/api/ai/workers/$WID/agentloop/reset" \
  -H 'Content-Type: application/json' -d '{"type":"e2e-test"}')"
NODES="$(printf '%s' "$RESET" | "$E2E_NODE_BIN" -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>{try{const j=JSON.parse(s);console.log(((j.data||{}).nodes||[]).map(n=>n.type).join(','))}catch(e){console.log('')}})")"
if [ -z "$NODES" ]; then
  echo "[e2e] 重置为 e2e-test 画布失败，原始响应："
  printf '%.600s\n' "$RESET"
  exit 2
fi
echo "[e2e] e2e-test 画布节点 = $NODES" >&2
case ",$NODES," in
  *,e2e,*) ;;
  *) echo "[e2e] 模板里没有 e2e 节点（前提不成立，套件会假通过）"; exit 2 ;;
esac

# ── 4. 跑 Playwright 验证
echo "[e2e] 运行验证脚本"
MOWEN_E2E_BASE="http://127.0.0.1:$E2E_PORT" \
NODE_PATH="$E2E_NODE_MODULES" "$E2E_NODE_BIN" "$E2E_HERE/verify_e2e_detail_panel.js" "$WID"
RC=$?

e2e_cleanup
if ! e2e_assert_port_free "$E2E_PORT"; then RC=2; fi
if ! e2e_assert_port_free "$E2E_FPORT"; then RC=2; fi

e2e_report "e2e_detail_panel" "$RC" "$T0"
exit $RC
