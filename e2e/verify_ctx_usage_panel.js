// 断言：上下文用量那枚进度条（含它的悬停窗体）在真浏览器里显示的就是后端 messages_compactions
// 那一行的读数，一格不多、一格不少、一格不自己算。
//
// 为什么契约测试不够、必须真 DOM + 真进程（对应 docs/context-compression-redesign.md §4）：
//   ① 数据是真的：契约测试吃的是自己播种的行，证明不了「提交前那一次真的落了一行」。
//      本套件只跑真调度器 + 真模型请求（假模型端点），那一行由 CompressForSubmit 自己写出来；
//   ② 接线是对的：端点把 segments_json 拆成五格、拿 sent_tokens 当分子、拿 window_tokens 当分母。
//      任何一格接错列，只有把「DOM 文案」和「端点响应」放进同一帧比对才看得出来 ——
//      静态围栏比的是源码字符串，比不出「渲染时取错了键」；
//   ③ 兜底估算真的死了：过去端点失败时前端按自己那套系数估一份，面板上看不出区别。
//      所以 C 组那个「一次都没提交过」的员工必须只有一句空态、连一个数字格都不画。
//
// 断言清单：
//   PRE* 前置：真跑出来的行确实带着真读数（provider 回传落进 sent_tokens、Σ分段==估算总量、
//        小预算那个员工真的被压过、没用过的员工确实没有行且响应里没有数字键）
//   A*   默认预算员工：顶部百分比 / 实际发送那一行 / 进度条宽度与档位 / 提交前那一行 /
//        阈值行 / 不该出现的两条（估算误差、⚠ 分段不等）/ 五格逐格 / 无读数两格 /
//        内容占用合计 / 分类详情弹窗（公式·文本长度·参数来源）
//   B*   contextTokenBudget=400 员工：压过之后那两行的排法（次数·最近一级·A→B、估算误差）、
//        切员工后输入框行那一格跟着换成当前员工的读数
//   G*   输入框行右端那枚进度条：请求带的 sessionId 就是回包那个会话 / 一格与窗体顶部同帧同值 /
//        宽度与档位同源 / 悬停真的展开窗体 / 移开收起（不吃 .open 状态位）/
//        悬停标题说全三件读数（已用量 · 总容量 · 百分比，2026-09-26 用户裁定）
//   C*   从未提交的员工：空态文案 = 后端 detail，且一个数字格都不画；进度条那一格同理是灰「—」，
//        不画进度带也不画 0%（两种空——「没有读数」与「还没读到」——在 title 与窗体里都要分得开）
//   E*   全程应用侧 console.error / pageerror 为 0
//
// 读面只有一个（2026-09-24 用户裁定删掉 dock 的「上下文用量」那一节，`#ctxDockBody` 与
// `#btnReloadCtxUsage` 随之消失）：下面的 dom 快照读的是进度条的悬停窗体 `#ctxGaugePop`，
// 它是 renderCtxUsage 的现在唯一宿主。窗体平时 display:none，所以整段用 textContent 而不是
// innerText（隐藏元素上 innerText 恒为空串，「没有数字格」那两条会因此变成恒真的假判据）。
//
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE;
const WID_A = process.argv[2];
const WID_B = process.argv[3];
const WID_C = process.argv[4];

// 与 fake_llm_usage.js 的剧本对上：首轮建文件（走工具），次轮收尾（纯文本）
const ARTIFACT = 'ctx-usage-artifact.md';
const MSG_CREATE = '请创建交付物文件 ' + ARTIFACT + '，内容给一大段中文占位文本。';
const MSG_WRAPUP = '再确认一次这个文件已经创建好，直接汇报，不要重复创建。';

const results = [];

// 统一走基座的 tally，只是把 results 省掉：基座签名是 check(results, name, ok, detail)，
// 逐条再传一遍同一个数组，写漏一处就得到「results.push is not a function」这种栈在
// 断言中间的假异常（本套件实机踩过一次），少一层手误就少一类说不清的红。
function check(name, ok, detail) {
  return H.check(results, name, ok, detail);
}

// k() 是 fmtChars 的**独立复刻**（≥1000 走 K、留一位小数）。刻意不复用页面里那个函数：
// 拿页面上的尺子量页面，渲染器自己算错就永远量不出来。
function k(n) {
  return n >= 1000 ? (n / 1000).toFixed(1) + 'K' : String(n);
}

async function req(method, url, body, timeoutMs) {
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), timeoutMs || 30000);
  try {
    const r = await fetch(url, {
      method,
      signal: ctrl.signal,
      headers: body ? { 'Content-Type': 'application/json' } : undefined,
      body: body ? JSON.stringify(body) : undefined
    });
    const text = await r.text();
    let json = null;
    try {
      json = JSON.parse(text);
    } catch (e) {
      /* 交给调用方看 status + 原文 */
    }
    return { status: r.status, json, raw: text };
  } finally {
    clearTimeout(timer);
  }
}

function usageUrl(wid) {
  return BASE + '/api/ai/workers/' + wid + '/context-usage';
}

// 打开面板（切员工 → 展开 dock → 主动刷新），并把「端点此刻的响应」与「DOM 此刻的排法」
// 装进同一次 evaluate 返回。分两次往返取就会给中间的重绘留出窗口，比对失去意义。
// 触发读数的方式是「切员工」本身（selectWorker → loadCtxUsage），dock 那个刷新按钮已随面板一起删除。
async function openPanel(page, wid) {
  // 两个 waiter 必须在切换**之前**一起挂上：先等 request 再等 response 会有一个窗口期 ——
  // 回包可能在那一次往返之间就到了，第二个 waiter 就永远等不到它（Playwright 只匹配注册之后的事件）。
  const [usageReq] = await Promise.all([
    page.waitForRequest(r => r.url().indexOf('/context-usage') >= 0, { timeout: 20000 }),
    page.waitForResponse(r => r.url().indexOf('/context-usage') >= 0 && r.status() === 200, { timeout: 20000 }),
    page.evaluate(id => window.selectWorker(id), wid)
  ]);
  // 窗体里必然有内容：有读数排读数，没读数排那一句空态 —— 两种都算「渲染发生过」。
  // 另一条判据是这一格不再写着「正在读取」：selectWorker 一进来就把 ctxLoaded 与缓存读数清成
  // 「还没问」（否则上一个员工的数会留在这一格冒充当前会话），所以这句话翻过去 = 本次回包已落地。
  await page.waitForFunction(
    () => {
      const g = document.querySelector('#ctxGauge');
      const b = document.querySelector('#ctxGaugePop');
      const t = g ? String(g.getAttribute('title') || '') : '';
      return !!g && t.indexOf('正在读取') < 0 && !!b && b.children.length > 0;
    },
    null,
    { timeout: 20000 }
  );
  await page.waitForTimeout(600);
  return page.evaluate(
    async url => {
      const payload = await (await fetch(url)).json();
      const j = payload && payload.data ? payload.data : null;
      const body = document.querySelector('#ctxGaugePop');
      const txt = n => (n ? String(n.textContent).trim() : null);
      const fill = body.querySelector('.ctx-bar-fill');
      // 输入框行右端那一格（进度条本体）与窗体取同一帧的数。
      const g = document.querySelector('#ctxGauge');
      const gp = document.querySelector('#ctxGaugePop');
      const gfill = g ? g.querySelector('.ctx-gauge-fill') : null;
      return {
        j,
        dom: {
          pct: txt(body.querySelector('.ctx-pct')),
          pctDetail: txt(body.querySelector('.ctx-pct-detail')),
          barWidth: fill ? fill.style.width : null,
          barClass: fill ? String(fill.className) : null,
          subs: Array.prototype.slice
            .call(body.querySelectorAll('.ctx-sub-detail'))
            .map(n => String(n.textContent).trim()),
          sectionLabel: txt(body.querySelector('.ctx-cat-section-label')),
          rows: Array.prototype.slice.call(body.querySelectorAll('.ctx-cat-item')).map(li => ({
            name: li.getAttribute('data-cat-name'),
            label: txt(li.querySelector('.ctx-cat-name')),
            mid: txt(li.querySelector('.ctx-cat-preq')),
            pct: txt(li.querySelector('.ctx-cat-pct'))
          })),
          empty: txt(body.querySelector('.ctx-empty')),
          numericCells: body.querySelectorAll('.ctx-pct, .ctx-cat-item').length,
          allText: String(body.textContent)
        },
        gauge: {
          title: g ? g.getAttribute('title') : null,
          pct: txt(g && g.querySelector('.ctx-gauge-pct')),
          barWidth: gfill ? gfill.style.width : null,
          barClass: gfill ? String(gfill.className) : null,
          none: txt(g && g.querySelector('.ctx-gauge-none')),
          // 空态与读数态必须同形同宽（2026-09-24 改判的形状）：轨道是量出来的 56px，整枚芯片的宽度
          // 是「第一次读到数时这一行抖不抖」的直接证据 —— 静态围栏只能钉成因，量不到这个。
          trackW: g && g.querySelector('.ctx-gauge-bar') ? g.querySelector('.ctx-gauge-bar').getBoundingClientRect().width : null,
          chipW: g ? g.getBoundingClientRect().width : null,
          // 窗体里其余那些读数不再单独抓一份：`dom` 读的就是这同一个 `#ctxGaugePop`（面板删除后
          // 只剩这一个面），两处各抓一遍只会得到两条恒等式。格数留着，是因为 G5 拿它比**回包**。
          popRows: gp ? gp.querySelectorAll('.ctx-cat-item').length : -1
        }
      };
    },
    '/api/ai/workers/' + wid + '/context-usage'
  ).then(r => Object.assign(r, { reqUrl: usageReq.url() }));
}

// 点开某一格的详情弹窗，读完即关。
async function openPopup(page, idx) {
  await page.evaluate(i => {
    document.querySelectorAll('#ctxGaugePop .ctx-cat-item')[i].click();
  }, idx);
  await page.waitForFunction(() => {
    const p = document.getElementById('ctxCatPopup');
    return p && p.classList.contains('active');
  }, null, { timeout: 5000 });
  const out = await page.evaluate(() => {
    const p = document.getElementById('ctxCatPopup');
    const txt = sel => {
      const n = p.querySelector(sel);
      return n ? String(n.textContent).trim() : null;
    };
    const r = {
      title: txt('.ctx-popup-title'),
      pct: txt('.ctx-popup-pct'),
      formula: txt('.ctx-detail-formula .ctx-detail-value'),
      len: txt('.ctx-detail-len'),
      params: txt('.ctx-params-table'),
      whole: String(p.innerText)
    };
    p.querySelector('.ctx-popup-close').click();
    return r;
  });
  await page.waitForFunction(() => {
    const p = document.getElementById('ctxCatPopup');
    return !p || !p.classList.contains('active');
  }, null, { timeout: 5000 });
  return out;
}

// preflight 真跑出数据：覆写 B 的预算 → 两个员工各两轮同步对话 → 取回三行读数，
// 并核对「这一行确实是真读数」（PRE* 那一组）。
// 返回 false = 前置本身没成立（对话跑不完、端点没吐数），后面的逐格比对无从谈起。
async function preflight() {
  // ── 前置 1：B 把预算压到 400，让提交前压缩真的动手
  // 判据只剩「水位 > 预算 × 触发比例」一条，400 × 0.85 = 340 一线稳定越过（同 compaction_ledger）。
  const put = await req('PUT', BASE + '/api/ai/workers/' + WID_B, { config: { contextTokenBudget: 400 } });
  check('PRE1 小预算员工的覆写配置写入成功', put.status < 400, 'HTTP ' + put.status + ' ' + put.raw.slice(0, 160));

  // ── 前置 2：两个员工各跑两轮（首轮建文件、次轮收尾），把历史长起来
  const chats = [];
  let chatErr = null;
  for (const wid of [WID_A, WID_B]) {
    for (const msg of [MSG_CREATE, MSG_WRAPUP]) {
      try {
        const r = await req('POST', BASE + '/api/ai/workers/' + wid + '/chat', { message: msg }, 240000);
        chats.push({ wid, status: r.status, raw: r.raw.slice(0, 120) });
      } catch (e) {
        // 一轮跑不完（超时 / 假模型自转）是环境异常，不是面板缺陷：单独记一条并按 2 退，
        // 否则整脚本死在一个未接住的 rejection 上，退出码变成 1，看不出是哪种红。
        chatErr = { wid, msg: String((e && e.message) || e) };
        break;
      }
    }
  }
  check(
    'PRE2 四轮同步对话全部 200',
    !chatErr && chats.length === 4 && chats.every(c => c.status === 200),
    JSON.stringify(chatErr || chats.filter(c => c.status !== 200))
  );
  if (chatErr) return false;

  const ja = ((await req('GET', usageUrl(WID_A))).json || {}).data;
  const jb = ((await req('GET', usageUrl(WID_B))).json || {}).data;
  const jc = ((await req('GET', usageUrl(WID_C))).json || {}).data;
  console.log('     A 行：' + JSON.stringify(ja && { w: ja.totalTokens, u: ja.usedTokens, s: ja.sentTokens, t: ja.threshold, ok: ja.segmentsOk }));
  console.log('     B 行：' + JSON.stringify(jb && { w: jb.totalTokens, u: jb.usedTokens, s: jb.sentTokens, n: jb.compressCount, st: jb.lastStage, e2: jb.estAfter }));

  check('PRE3 跑过对话的员工有读数行', !!(ja && ja.available === true), JSON.stringify(ja).slice(0, 200));
  // 假模型报的是**与请求规模成比例**的 prompt_tokens（仓库里其余假模型都回 1）。
  // 这一条量的是「provider 回传的数真的走完了 响应 → SetContextUsageSentTokens → 那一列 → 端点」。
  check(
    'PRE4 provider 回传落进 sent_tokens 且 sentSource=usage',
    !!(ja && ja.sentTokens > 1 && ja.sentSource === 'usage'),
    JSON.stringify(ja && { sentTokens: ja.sentTokens, sentSource: ja.sentSource })
  );
  // 方案 §4 的自证断言 1 落在真数据上（不是夹具里凑出来的相等）。
  check('PRE5 分段读数合计等于估算总量（segmentsOk）', !!(ja && ja.segmentsOk === true),
    JSON.stringify(ja && { segments: ja.segments, used: ja.usedTokens })
  );
  check('PRE6 小预算员工真的被提交前压缩过', !!(jb && jb.compressCount >= 1),
    JSON.stringify(jb && { compressCount: jb.compressCount, lastStage: jb.lastStage, estAfter: jb.estAfter })
  );
  // 「没有行」必须是「没有读数」，不能是「读数为 0」：数字键压根不该出现在响应里。
  check(
    'PRE7 从未提交的员工：available=false 且响应里没有数字键',
    !!(jc && jc.available === false && jc.totalTokens === undefined && jc.usedTokens === undefined && jc.categories && jc.categories.length === 0),
    JSON.stringify(jc).slice(0, 240)
  );
  return !!(ja && ja.available && jb && jb.available && jc);
}

(async () => {
  if (!BASE || !WID_A || !WID_B || !WID_C) {
    console.log('[e2e] 用法：node verify_ctx_usage_panel.js <workerA> <workerB(小预算)> <workerC(从未提交)>');
    process.exitCode = 2;
    return;
  }

  let browser = null;
  let crashed = false;
  let goOn = false;
  try {
    goOn = await preflight();
  } catch (e) {
    console.log('  FAIL  前置异常：' + (e && e.message));
    crashed = true;
  }

  // 前置没成立 = 环境异常（按 2 退，让人去读服务端日志），不与「面板把某一格排错了」
  // （按 1 退）混成同一种红 —— 后者才需要进浏览器段逐格比对。
  if (crashed || !goOn) {
    console.log('  前置未通过：没跑出一行真读数，跳过逐格比对（原因见上面 PRE* 与异常信息）');
    await H.finish(results, null, 2);
    return;
  }

  try {
    browser = await H.launch();
    const opened = await H.openApp(browser, BASE, WID_A);
    const page = opened.page;

    // ══ A：默认预算、没压过 ══════════════════════════════════════════
    const sa = await openPanel(page, WID_A);
    const ja2 = sa.j;
    const dom = sa.dom;
    const sentPct = ja2.totalTokens > 0 ? ((ja2.sentTokens / ja2.totalTokens) * 100).toFixed(1) : '0.0';

    check('A1 顶部百分比 = sentTokens ÷ 当次窗口', dom.pct === sentPct + '%',
      JSON.stringify({ dom: dom.pct, want: sentPct + '%', sent: ja2.sentTokens, win: ja2.totalTokens })
    );
    check('A2 实际发送那一行 = 真回传 ÷ 当次窗口（provider 回传）',
      dom.pctDetail === '实际发送 ' + k(ja2.sentTokens) + '/' + k(ja2.totalTokens) + ' tokens（provider 回传）',
      JSON.stringify({ dom: dom.pctDetail, sent: ja2.sentTokens, win: ja2.totalTokens })
    );
    // 宽度与档位：分子或分母算错时两处一起错，所以两处都钉。
    const wantLevel = Number(sentPct) < 60 ? 'low' : Number(sentPct) < 85 ? 'mid' : 'high';
    check('A3 进度条宽度与档位按同一百分比',
      dom.barWidth === Math.min(Number(sentPct), 100) + '%' && dom.barClass === 'ctx-bar-fill ' + wantLevel,
      JSON.stringify({ w: dom.barWidth, cls: dom.barClass, want: sentPct + '%', level: wantLevel })
    );
    check('A4 提交前那一行：估算读数 + 未触发（不是「0 次」，也不是旧值）',
      dom.subs.indexOf('本次提交前估算 ' + k(ja2.usedTokens) + ' tokens · 提交前压缩未触发') >= 0,
      JSON.stringify(dom.subs)
    );
    const wantThreshold = '触发阈值 ' + k(ja2.threshold) + ' tokens' + (ja2.truncated ? ' · 最近一次已截断兜底' : '');
    check('A5 阈值那一行取自同一行的那一列', dom.subs.indexOf(wantThreshold) >= 0,
      JSON.stringify({ dom: dom.subs, want: wantThreshold })
    );
    check('A6 没压过时不排「估算误差」，分段对得上时不排 ⚠',
      !dom.subs.some(s => s.indexOf('估算误差') >= 0) && !dom.subs.some(s => s.indexOf('⚠') >= 0),
      JSON.stringify(dom.subs)
    );

    const cats = ja2.categories || [];
    check('A7 分类恰好六格', cats.length === 6 && dom.rows.length === 6,
      JSON.stringify({ json: cats.length, dom: dom.rows.length })
    );
    const measured = cats.map((x, i) => ({ i, x })).filter(o => o.x.tokens != null);
    check('A8 恰好三格有读数、两格是 null（不是 0）',
      measured.length === 5 && cats.filter(x => x.tokens === null).length === 1,
      JSON.stringify(cats.map(x => ({ n: x.name, t: x.tokens === undefined ? 'missing' : x.tokens })))
    );
    // 逐格比对，而不是「文案里出现过某分类」：接错列时五格里可能有一格数值侥幸相同。
    let cellBad = null;
    cats.forEach((x, i) => {
      const row = dom.rows[i];
      const wantMid = x.tokens != null ? k(x.tokens) + ' tokens' : '无读数';
      const wantPct = x.pct != null ? x.pct.toFixed(1) + '%' : '—';
      if (!row || row.name !== x.name || row.mid !== wantMid || row.pct !== wantPct) {
        cellBad = cellBad || { idx: i, want: { name: x.name, mid: wantMid, pct: wantPct }, got: row };
      }
    });
    check('A9 五格逐格等于端点那一格（null 排成「无读数 / —」）', !cellBad, JSON.stringify(cellBad));
    const sumPct = cats.reduce((s, x) => s + (x.pct != null ? x.pct : 0), 0);
    check('A10 合计行 = 有读数那几格占比之和（与顶部同一个分母）',
      dom.sectionLabel === '内容占用（占窗口 ' + (sumPct > 0 ? sumPct.toFixed(1) + '%' : '—') + '）',
      JSON.stringify({ dom: dom.sectionLabel, sum: sumPct })
    );
    // 旧口径那格（按字符数算的「已存储 N tokens」）不得回来。
    check('A11 面板里没有按字符算的旧口径那一格', dom.allText.indexOf('已存储') < 0,
      dom.allText.replace(/\s+/g, ' ').slice(0, 220)
    );

    const popup = await openPopup(page, measured[0].i);
    const c0 = cats[measured[0].i];
    const wantFormula =
      k(c0.tokens) + ' tokens / ' + k(ja2.totalTokens) + ' tokens（当次窗口）× 100% = ' + c0.pct.toFixed(1) + '%';
    check('A12 分类详情：公式的分母是当次落库的窗口，不是别的数',
      popup.title === c0.label && popup.formula === wantFormula,
      JSON.stringify({ title: popup.title, formula: popup.formula, want: wantFormula })
    );
    check('A13 分类详情：文本长度 = 那一格落库的 chars',
      Number(String(popup.len || '').replace(/[^\d]/g, '')) === c0.chars,
      JSON.stringify({ len: popup.len, chars: c0.chars })
    );
    check('A14 分类详情：参数来源点名三个真实配置键（读数有出处，不是硬编码）',
      ['ai.context.maxTokens', 'ai.context.compactTriggerPercent', 'ai.context.tokenBudget'].every(s => (popup.params || '').indexOf(s) >= 0),
      JSON.stringify({ params: (popup.params || '').replace(/\s+/g, ' ').slice(0, 220) })
    );
    // 无读数那一格：必须明说「没有读数」，不能排成「0 ÷ 窗口 × 100% = 0.0%」。
    const nullIdx = cats.map((x, i) => (x.tokens == null ? i : -1)).filter(i => i >= 0)[0];
    const popupNull = await openPopup(page, nullIdx);
    check('A15 无读数那一格的详情：不写分母也不乘 100',
      popupNull.formula.indexOf('没有读数') >= 0 && popupNull.formula.indexOf('×') < 0 && popupNull.pct === '无读数',
      JSON.stringify(popupNull).slice(0, 300)
    );
    // 「消息构建说明」弹窗与按分类手工压缩已整链删除（2026-09-25 用户裁定），此处不再有 A16。

    // ══ G：输入框行右端那枚进度条（常驻一格 + 悬停窗体）══════════════════
    // 抓请求 URL 而不是抓 DOM 里的 sessionId：面板显示的是「谁的会话」只有发出去的参数说得清，
    // 而回落 default 会话这个既有缺陷在 DOM 上完全看不出来（读数是真的，只是不是这个会话的）。
    const askedSid = (() => {
      try {
        return new URL(sa.reqUrl).searchParams.get('sessionId');
      } catch (e) {
        return '<URL 解析失败:' + sa.reqUrl + '>';
      }
    })();
    check('G1 请求带上当前会话，回包 sessionId 与之相同（不再回落 default 会话）',
      askedSid !== null && askedSid !== '' && askedSid === ja2.sessionId,
      JSON.stringify({ asked: askedSid, row: ja2.sessionId })
    );
    const ga = sa.gauge;
    // 芯片上那个数（paintCtxGauge 折的）与窗体顶部那个数（renderCtxUsage 折的）出自两个函数，
    // 同一帧比对一次，才说明没有第二处真相。
    check('G2 那一格的百分比与窗体顶部同一帧同值', ga.pct === dom.pct && ga.pct === sentPct + '%',
      JSON.stringify({ gauge: ga.pct, pop: dom.pct, want: sentPct + '%' })
    );
    // 宽度用 parseFloat 比：Number("16%") 是 NaN（Number 不剥单位），而浏览器把 "16.0%" 规范化成 "16%"。
    check('G3 那一格的宽度与档位与面板同源（阈值只有一处生产者）',
      parseFloat(ga.barWidth) === Math.min(Number(sentPct), 100) && ga.barClass === 'ctx-gauge-fill ' + wantLevel,
      JSON.stringify({ w: ga.barWidth, cls: ga.barClass, want: Math.min(Number(sentPct), 100) + '%', level: wantLevel })
    );
    // 悬停：窗体必须真的展开，且展开的是面板那份排版（同一串 DOM，不是另写一份）。
    await page.hover('#ctxGauge');
    await page.waitForTimeout(250);
    const hov = await page.evaluate(() => {
      const gp = document.querySelector('#ctxGaugePop');
      const r = gp.getBoundingClientRect();
      return { display: getComputedStyle(gp).display, w: r.width, h: r.height, top: r.top };
    });
    check('G4 悬停真的展开窗体（CSS :hover，非点击驱动）',
      hov.display === 'block' && hov.w > 100 && hov.h > 60 && hov.top < 1e4,
      JSON.stringify(hov)
    );
    // 读面只剩窗体这一处之后，「窗体 vs 面板」那种跨面比对已经没有第二个面可比了（原 G5 因此作废）。
    // 换成拿**后端回包**当尺子量窗体：格数必须由数据说话，不是窗体自己数自己。
    // （曾经还顺手断过一句 `.ctx-pop-hint` 提示行 —— 那个类名在产品里已经不存在了，留着是假判据。）
    check('G5 窗体里的分类格数 = 回包 categories 条数',
      sa.gauge.popRows === cats.length && cats.length === 6,
      JSON.stringify({ popRows: sa.gauge.popRows, cats: cats.length })
    );
    await page.mouse.move(4, 4);
    await page.waitForTimeout(250);
    const off = await page.evaluate(() => getComputedStyle(document.querySelector('#ctxGaugePop')).display);
    check('G6 鼠标移开窗体收起，且收起不依赖 .open 状态位', off === 'none', 'display=' + off);
    // 悬停标题（2026-09-26 裁定：芯片面上只有百分比与一根轨道，回答不了「还剩多少」）。
    // 两个数刻意用本文件里那台独立的 k() 现算：读页面自己格式化的串等于让尺子量自己。
    const tipG = ga.title || '';
    check('G7 悬停标题说全三件读数（已用量 / 总容量 / 百分比），且百分比就是芯片上那一枚',
      tipG.indexOf('已用量') >= 0 && tipG.indexOf('总容量') >= 0 &&
        tipG.indexOf(k(ja2.sentTokens)) >= 0 && tipG.indexOf(k(ja2.totalTokens)) >= 0 &&
        ga.pct.length > 0 && tipG.indexOf(ga.pct) >= 0,
      JSON.stringify({ title: tipG, chipPct: ga.pct, sent: ja2.sentTokens, total: ja2.totalTokens })
    );

    // ══ B：小预算，提交前真的压过 ══════════════════════════════════════
    const sb = await openPanel(page, WID_B);
    const jb2 = sb.j;
    const db = sb.dom;
    const comp = jb2.compression || {};
    const wantCompText =
      '提交前压缩 ' + comp.count + ' 次 · 最近一级 ' + comp.lastStage +
      ' · 最近 ' + k(comp.estBefore || jb2.usedTokens) + ' → ' + k(jb2.estAfter) + ' tokens';
    check('B1 压过之后那一行：次数 · 最近一级 · 最近 A→B（全是同一行的读数）',
      db.subs.indexOf('本次提交前估算 ' + k(jb2.usedTokens) + ' tokens · ' + wantCompText) >= 0,
      JSON.stringify({ subs: db.subs, want: wantCompText })
    );
    const diff = comp.estAfter - jb2.sentTokens;
    const errLine = db.subs.filter(s => s.indexOf('估算误差') >= 0)[0];
    check('B2 估算误差 = 同一次提交的 est_after 与真回传之差（缺任一条就不该有这一行）',
      !!errLine && errLine.indexOf((diff >= 0 ? '+' : '-') + k(Math.abs(diff)) + ' tokens') >= 0 &&
        errLine.indexOf('估算 ' + k(comp.estAfter) + ' / 实测 ' + k(jb2.sentTokens)) >= 0,
      JSON.stringify({ errLine, estAfter: comp.estAfter, sent: jb2.sentTokens })
    );
    const sentPctB = jb2.totalTokens > 0 ? ((jb2.sentTokens / jb2.totalTokens) * 100).toFixed(1) : '0.0';
    check('B3 顶部百分比仍按真回传 ÷ 窗口（压过也不换分母）', db.pct === sentPctB + '%',
      JSON.stringify({ dom: db.pct, want: sentPctB + '%' })
    );
    check('B4 两个员工的窗口读数是同一列口径（同模型同配置，不是各自现算）',
      jb2.totalTokens === ja2.totalTokens, JSON.stringify({ b: jb2.totalTokens, a: ja2.totalTokens })
    );
    // 切员工后那一格必须换成新员工的数：进门前先用「手上那份旧读数」画过一次，
    // 少掉回包里那一次重绘，界面上就永远停在上一个员工的百分比——数字是真的，只是不是这个员工的。
    // （判据只比同一帧里的窗格与面板，不比两个员工之间数值是否不同：那会侥幸相同。）
    check('B5 切员工后进度条跟着换成当前员工的读数（不是上一个员工留下的那个数）',
      sb.gauge.pct === db.pct,
      JSON.stringify({ gauge: sb.gauge.pct, pop: db.pct, prevWorker: sa.gauge.pct })
    );

    // ══ C：一次都没提交过 ════════════════════════════════════════════
    const sc = await openPanel(page, WID_C);
    check('C1 从未提交的员工只有一句空态，文案取自后端 detail',
      !!sc.dom.empty && sc.dom.empty === sc.j.detail && sc.dom.empty.indexOf('这个会话还没有用量读数') >= 0,
      JSON.stringify({ empty: sc.dom.empty })
    );
    check('C2 空态里一个数字格都不画（不做本地兜底估算）',
      sc.dom.numericCells === 0 && sc.dom.allText.indexOf('tokens') < 0,
      JSON.stringify({ cells: sc.dom.numericCells, text: sc.dom.allText.replace(/\s+/g, ' ').slice(0, 160) })
    );
    // 同一口径也要在进度条这一格成立：没有读数画灰「—」，不画 0%（0% 是一句几乎必然为假的断言）。
    // 但轨道照画 —— 空态那一格原本塌成一枚圆圈里的孤零零破折号，既认不出是仪表，
    // 第一次读到数时芯片又整个跳宽一次（2026-09-24 改判的形状，口径没动）。
    const gc = sc.gauge;
    check('C3 没有读数的会话：轨道照画（空着）+ 数字位是灰「—」，不画填充也不画百分比',
      gc.none === '—' && gc.barWidth === null && gc.pct === null && gc.trackW === 56,
      JSON.stringify({ none: gc.none, bar: gc.barWidth, pct: gc.pct, trackW: gc.trackW })
    );
    check('C6 空态与读数态同宽（第一次读到数时那一行不跳）',
      gc.chipW !== null && sa.gauge.chipW !== null && Math.abs(gc.chipW - sa.gauge.chipW) < 0.5,
      JSON.stringify({ emptyChip: gc.chipW, readingChip: sa.gauge.chipW, readingPct: sa.gauge.pct })
    );
    // 原 C4 断的是「dock 面板空态 vs 悬停窗体空态」两处一致；面板删除后只剩窗体这一个面，
    // 那句已经和 C1/C2 是同一句话了，此处不再有 C4。
    check('C5 灰「—」的标题说的是这个会话没有读数（后端那句 detail），不是「正在读取」',
      gc.title === sc.j.detail && (gc.title || '').indexOf('正在读取') < 0,
      JSON.stringify({ title: gc.title })
    );

    // ══ E：全程零前端报错 ════════════════════════════════════════════
    check('E1 应用侧 console.error 为 0', opened.h.errors.length === 0, opened.h.errors.slice(0, 3).join(' | '));
    check('E2 pageerror 为 0', opened.h.pageErrors.length === 0, opened.h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    // 前置都跑出来了，浏览器段还抛（选择器改名、弹窗打不开）就是被测行为的问题：
    // 记一条 FAIL 并按 1 退，同时把栈打出来，别让它变成一个说不清的环境码。
    console.log('  FAIL  浏览器段异常：' + (e && e.stack ? e.stack : e));
    results.push({ name: '浏览器段异常退出', pass: false, detail: String((e && e.message) || e) });
  } finally {
    await H.finish(results, browser);
  }
})();
