// verify_chat_live.js — 真实 LLM 端点聊天 e2e（同步 /chat 端点）
//
// 用 http://192.168.8.223:8883/v1  Qwen3.6-35B-A3B-8bit  apikey=1qaz2WSX3edc
// 对真实 worker 跑端到端聊天，断言 success=true 且 history 含非空助手回复。
// 单 worker 内部重试（覆盖瞬时错误）+ 外层整体重试，直到全绿或达上限。
//
// 用法: node e2e/verify_chat_live.js [baseURL] [maxOuterAttempts]
// 依赖: 内置 fetch (Node 18+)，无需第三方包。

const BASE = process.argv[2] || "http://127.0.0.1:8080";
const MAX_OUTER = parseInt(process.argv[3] || "6", 10);
const PER_WORKER_RETRY = 3;
const CHAT_TIMEOUT_MS = 180_000;
const PROBE_PROMPT = "用一句话介绍你自己。";

// 目标 worker（库里 apiKey 已修正为真实明文）
const TARGETS = [
  { id: "w-mtd7ue8e3l88e39f", name: "frontend_dev" },
  { id: "w-mtd7p9vy10b8846", name: "数据分析助手" },
];

function sleep(ms) { return new Promise(r => setTimeout(r, ms)); }

// 取 history 里最后一条 assistant 文本
function lastAssistantText(history) {
  if (!Array.isArray(history)) return "";
  for (let i = history.length - 1; i >= 0; i--) {
    const m = history[i];
    if (m && m.role === "assistant") {
      const c = m.content;
      if (typeof c === "string") return c.trim();
      if (c && typeof c === "object") {
        const parts = c.content || c.text;
        if (typeof parts === "string") return parts.trim();
      }
    }
  }
  return "";
}

async function chatOnce(worker) {
  // 建独立会话，避免复用默认会话导致上下文累积
  const sr = await fetch(`${BASE}/api/ai/workers/${worker.id}/sessions`, {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ title: "e2e-chat" }),
  });
  const sj = await sr.json().catch(() => ({}));
  const sid = sj && sj.data && sj.data.id;
  if (!sid) return { ok: false, error: `CREATE_SESSION_FAIL ${JSON.stringify(sj).slice(0, 120)}` };

  const resp = await fetch(`${BASE}/api/ai/workers/${worker.id}/chat`, {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ text: PROBE_PROMPT, sessionId: sid }),
  });
  const j = await resp.json().catch(() => ({}));
  const data = j.data || {};
  const reply = lastAssistantText(data.history);
  const success = data.success === true;
  const ok = success && reply.length > 0;
  return { ok, reply, error: success ? null : (data.error || `HTTP ${resp.status}`), events: 0 };
}

function isTransient(err) {
  if (!err) return false;
  return /404|401|ECONNRESET|ETIMEDOUT|fetch failed|network|timeout/i.test(err);
}

async function run() {
  console.log(`== chat e2e @ ${BASE} | maxOuter=${MAX_OUTER} perWorkerRetry=${PER_WORKER_RETRY}`);
  let outer = 0, lastReport = "";
  while (outer < MAX_OUTER) {
    outer++;
    console.log(`\n--- 外层尝试 ${outer}/${MAX_OUTER} ---`);
    const results = [];
    let allOk = true;
    for (const w of TARGETS) {
      let attempt = 0, res = null;
      while (attempt < PER_WORKER_RETRY) {
        attempt++;
        res = await chatOnce(w);
        if (res.ok) break;
        if (!isTransient(res.error) || attempt === PER_WORKER_RETRY) break;
        console.log(`   [${w.name}] 瞬时错误(${String(res.error).slice(0,60)}), 重试 ${attempt}/${PER_WORKER_RETRY}…`);
        await sleep(2500);
      }
      results.push({ w, res });
      if (!res.ok) allOk = false;
      const tag = res.ok ? "✅ PASS" : "❌ FAIL";
      const preview = res.reply ? res.reply.slice(0, 40).replace(/\n/g, " ") : "";
      console.log(`   ${tag} ${w.name} (${w.id}) replyLen=${(res.reply || "").length} :: ${preview}${res.error ? " | err=" + String(res.error).slice(0, 80) : ""}`);
    }
    lastReport = results.map(r => `${r.w.name}=${r.res.ok ? "OK" : "FAIL"}`).join(" ");
    if (allOk) {
      console.log(`\n🎉 全部通过 (${lastReport})，共 ${outer} 次外层尝试。`);
      process.exit(0);
    }
    console.log(`   本轮未全绿 (${lastReport})，等待后重试…`);
    await sleep(4000);
  }
  console.log(`\n⛔ 达到上限仍未全绿 (${lastReport})。`);
  process.exit(1);
}

run().catch(e => { console.error("FATAL", e); process.exit(2); });
