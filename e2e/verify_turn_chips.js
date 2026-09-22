// 断言：聊天轮次脚部的两枚芯片 ——「步骤 i / n」（模型自报 todo 清单）与「N 个文件已修改」
//（影子 git 快照的净 diff），在真浏览器、真进程、真 SSE 流下的完整生命周期。
//
// 为什么必须真进程 + 真浏览器：这两枚芯片的承诺全都跨层，任何单层测不出来：
//   ① 数据源：文件清单来自 messages.files_json，而它由 RunChat 收尾的 defer 写入，
//      且 DONE 帧的 history 是发帧时才从库里重建 —— 「本轮结束就能看到芯片」是时序承诺，
//      只有真调度器能给（假通过的最爱就是手工塞 history）；
//   ② 覆盖面：这一轮的文件是 run_terminal_cmd 用 shell 重定向写的，**工具层根本看不到**，
//      芯片却报出来了，才证明影子快照真的在盯工作区而不是在数工具参数；
//   ③ 实时性：步骤芯片必须在轮次进行中就挂着转圈，收尾后一个转圈都不留
//      （残留 spinner = 被「停止」的运行永远显示「进行中」）；
//   ④ 归属：一轮只允许一枚步骤芯片（实时芯片要能被历史芯片接管，不能两份并存）。
//
// 断言清单：
//   C0 假模型剧本按序走完（不同步时后面全红，先钉住前提）
//   C1 轮次进行中：步骤芯片已出现且标签是「步骤 0 / 3」（in_progress 不算完成）
//   C2 芯片出现顺序：存在某一帧只有步骤芯片、没有文件芯片（文件芯片必须等轮次收尾）
//   C3 全程同一时刻最多 1 枚步骤芯片（实时芯片被历史芯片接管，不重复）
//   C4 轮次收尾：「步骤 3 / 3」+ 整块聊天区零 .mk-run（残留 in_progress 已结算）
//   C5 转圈的动画真的挂在 .mk-run 上（computed animation-name = chipSpin，防「有类无帧」）
//   C6 文件芯片「1 个文件已修改 +1 -0」，弹层那一行 A / chip-probe.txt / +1 / -0
//   C7 点击展开/收起：computed display 真的在 none↔block 之间切（防 CSS 选择器与类名脱钩）
//   C8 弹层逐行：3 行、全 ✓、标题文案与 todo 一致
//   C9 刷新后两枚芯片都在且不再有转圈（芯片来自库里，不是内存）
//   C10 第二轮纯文本零改动：不新增任何芯片/脚部行（宁缺不假）
//   C11 二进制行的渲染口径：B 标记 + 不显示行数（真实套件造不出二进制文件，用渲染器直接验）
//   C12 口径纯函数：todo 清单解析 + 计数（整表覆盖、收尾结算）在真页面里成立
//   C13 应用侧 console.error / pageerror 为 0
//
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
const H = require('./lib/harness.js');
const http = require('http');

const BASE = process.env.MOWEN_E2E_BASE;
const FAKE = process.env.MOWEN_FAKE_URL;
const WID = process.argv[2];

const STEPS_LABEL = /^步骤 (\d+) \/ (\d+)$/;
const FILES_LABEL = /^(\d+) 个文件已修改$/;
const PROBE = 'chip-probe.txt';

function getJson(url) {
  return new Promise((resolve, reject) => {
    http.get(url, { agent: false }, res => {
      let s = '';
      res.setEncoding('utf8');
      res.on('data', d => (s += d));
      res.on('end', () => {
        try { resolve({ status: res.statusCode, json: JSON.parse(s) }); }
        catch (e) { reject(new Error(url + ' 非 JSON(' + res.statusCode + '): ' + s.slice(0, 200))); }
      });
    }).on('error', reject);
  });
}

async function fakeSteps() {
  const r = await getJson(FAKE + '/__log');
  return ((r.json && r.json.steps) || []).map(s => s.step);
}

async function waitFor(pred, timeoutMs, intervalMs) {
  const deadline = Date.now() + timeoutMs;
  let last = null;
  while (Date.now() < deadline) {
    last = await pred();
    if (last && last.ok) return last;
    await new Promise(r => setTimeout(r, intervalMs || 200));
  }
  return last || { ok: false };
}

// 芯片快照：DOM 里当前每一枚芯片的标签 + 是否还在转圈 + 它所在的脚部行。
// 用 MutationObserver 全程记录，是为了把「芯片什么时候出现」这件本质上拼时序的事
// 变成一次性的读数组 —— 靠轮询去抓「进行中那枚芯片」必然偶发漏帧（漏帧就成了假失败）。
function installTrail(page) {
  return page.evaluate(() => {
    window.__chipTrail = [];
    window.__chipObs && window.__chipObs.disconnect();
    const body = document.querySelector('#chatBody');
    const snap = () => {
      const chips = Array.prototype.slice.call(body.querySelectorAll('.turn-chip')).map(c => {
        const lb = c.querySelector('.tc-label');
        const foot = c.closest('.msg-foot');
        return {
          label: lb ? String(lb.textContent) : '',
          run: !!c.querySelector('.mk-run'),
          foot: foot ? Array.prototype.slice.call(foot.querySelectorAll('.turn-chip')).length : 0
        };
      });
      const prev = window.__chipTrail[window.__chipTrail.length - 1];
      if (JSON.stringify(prev) !== JSON.stringify(chips)) window.__chipTrail.push(chips);
    };
    window.__chipObs = new MutationObserver(snap);
    window.__chipObs.observe(body, { childList: true, subtree: true, characterData: true });
    window.__snapChips = snap;
    snap();
    return window.__chipTrail.length;
  });
}

function readTrail(page) {
  return page.evaluate(() => {
    window.__snapChips && window.__snapChips();
    return window.__chipTrail || [];
  });
}

// 当前 DOM 上两枚芯片的结构化读数（含弹层逐行与 computed style）。
function chipState(page) {
  return page.evaluate(() => {
    const px = (node, prop) => getComputedStyle(node)[prop];
    const chips = Array.prototype.slice.call(document.querySelectorAll('#chatBody .turn-chip')).map(c => {
      const lb = c.querySelector('.tc-label');
      const sum = c.querySelector('.tc-sum');
      const pop = c.querySelector('.chip-pop');
      const rows = Array.prototype.slice.call(c.querySelectorAll('.pop-row')).map(r => ({
        kind: (function () { const k = r.querySelector('.pop-kind'); return k ? k.className + '|' + k.textContent : ''; })(),
        mark: (function () { const m = r.querySelector('.chip-mark'); return m ? m.className + '|' + m.textContent : ''; })(),
        text: (function () { const t = r.querySelector('.pop-text') || r.querySelector('.pop-path'); return t ? String(t.textContent) : ''; })(),
        plus: (function () { const p = r.querySelector('.tc-plus'); return p ? p.textContent : ''; })(),
        minus: (function () { const m = r.querySelector('.tc-minus'); return m ? m.textContent : ''; })()
      }));
      const run = c.querySelector('.mk-run');
      return {
        label: lb ? String(lb.textContent) : '',
        open: c.classList.contains('open'),
        popDisplay: pop ? px(pop, 'display') : '(无弹层)',
        sumText: sum ? String(sum.textContent) : '',
        rows: rows,
        runCount: c.querySelectorAll('.mk-run').length,
        runAnim: run ? px(run, 'animationName') : ''
      };
    });
    return {
      chips: chips,
      foots: document.querySelectorAll('#chatBody .msg-foot').length,
      totalRun: document.querySelectorAll('#chatBody .mk-run').length,
      assistants: document.querySelectorAll('#chatBody .tmsg.assistant').length
    };
  });
}

function labelsOf(snap) {
  return snap.map(c => c.label).join(' || ');
}

(async () => {
  const results = [];
  let browser = null;
  try {
    if (!BASE || !FAKE) throw new Error('缺少 MOWEN_E2E_BASE / MOWEN_FAKE_URL（由 run_turn_chips.sh 注入）');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 2000 });

    await installTrail(page);

    // ── 第一轮：走完整剧本（见 C0）
    const MSG1 = '芯片套件第一轮：请分步骤创建探针文件';
    await page.fill('#chatInput', MSG1);
    await page.click('#btnSend');

    const live = await waitFor(async () => {
      const trail = await readTrail(page);
      const hit = trail.find(f => f.some(c => STEPS_LABEL.test(c.label)));
      return { ok: !!hit, trail: trail };
    }, 40000);

    // ── C1 进行中就有芯片，且 in_progress 不计入完成数
    const firstSteps = (live.trail.find(f => f.some(c => STEPS_LABEL.test(c.label))) || []).filter(c => STEPS_LABEL.test(c.label));
    H.check(results, 'C1 轮次进行中即出现步骤芯片，且标签为「步骤 0 / 3」',
      firstSteps.length === 1 && firstSteps[0].label === '步骤 0 / 3',
      labelsOf(firstSteps.length ? firstSteps : (live.trail[live.trail.length - 1] || [])));

    // ── C2 文件芯片必须等到轮次收尾：存在「只有步骤芯片」的那一帧
    const onlyStepsFrame = (live.trail || []).find(f =>
      f.length === 1 && STEPS_LABEL.test(f[0].label) && !f[0].label.match(FILES_LABEL));
    H.check(results, 'C2 存在「只有步骤芯片、尚无文件芯片」的中间帧（文件芯片等收尾）',
      !!onlyStepsFrame, JSON.stringify(live.trail && live.trail.slice(0, 6)));

    // ── C5 转圈的那一枚真的在动：动画名必须挂在 .mk-run 上（只有类名、没有 keyframes 也一样不转）。
    // 必须在轮次进行中抓：收尾后 in_progress 已结算成 ✓，DOM 上再也不留 spinner。
    const liveSample = await chipState(page);
    const liveRunAnim = (liveSample.chips.find(c => c.runCount > 0) || {}).runAnim || '';
    H.check(results, 'C5 进行中的 spinner 真的绑定 chipSpin 动画',
      /chipSpin/.test(liveRunAnim), 'runAnim=' + liveRunAnim + ' chips=' + labelsOf(liveSample.chips));

    // ── C4 轮次收尾：结算 + 零转圈
    const settled = await waitFor(async () => {
      const s = await chipState(page);
      const step = s.chips.find(c => STEPS_LABEL.test(c.label));
      return { ok: !!step && step.label === '步骤 3 / 3' && s.totalRun === 0 && s.chips.length >= 2, s: s };
    }, 60000);
    const st = settled.s || await chipState(page);
    H.check(results, 'C4 收尾后步骤芯片为「步骤 3 / 3」且聊天区零转圈',
      settled.ok, labelsOf(st.chips) + ' totalRun=' + st.totalRun);

    // 剧本按序走完 —— 在轮次收尾后读，此时 4 次调用都已落进假模型日志。
    const seq0 = await fakeSteps();
    H.check(results, 'C0 假模型四步剧本按序走完（不同步时上面各条必红，先钉前提）',
      seq0.slice(0, 4).join(',') === 'todo_v1,shell_write,todo_v2,answer', seq0.join(','));

    // ── C3 全程同一时刻最多 1 枚步骤芯片（实时芯片交给历史芯片接管，不并存）
    const dupFrame = (await readTrail(page)).find(f => f.filter(c => STEPS_LABEL.test(c.label)).length > 1);
    H.check(results, 'C3 任一时刻步骤芯片至多 1 枚（无实时/历史并存）', !dupFrame,
      dupFrame ? JSON.stringify(dupFrame) : 'ok');

    // ── C6 文件芯片：计数、汇总行数、弹层那一行的 A/路径/+1/-0
    const filesChip = st.chips.find(c => FILES_LABEL.test(c.label));
    H.check(results, 'C6a 文件芯片为「1 个文件已修改」', !!filesChip && filesChip.label === '1 个文件已修改',
      filesChip ? filesChip.label : labelsOf(st.chips));
    const row = filesChip ? filesChip.rows[0] : null;
    H.check(results, 'C6b shell 重定向写的文件也在清单里（影子快照的直接证据）',
      !!row && row.text === PROBE && /pk-add/.test(row.kind) && row.kind.endsWith('A') &&
      row.plus === '+1' && row.minus === '-0', JSON.stringify(row || {}));
    H.check(results, 'C6c 芯片汇总行数 +1 -0',
      !!filesChip && filesChip.sumText.replace(/\s/g, '') === '+1-0',
      filesChip ? filesChip.sumText : '');
    H.check(results, 'C6d 两枚芯片同属一行脚部（每轮一行，不各起一行）',
      st.foots === 1 && st.chips.length === 2, 'foots=' + st.foots + ' chips=' + st.chips.length);

    // ── C7 点击真的切换可见性（类名与 CSS 选择器脱钩时 display 会纹丝不动）
    const stepsIdx = st.chips.findIndex(c => STEPS_LABEL.test(c.label));
    const popOf = async (i) => {
      const only = await page.evaluate(a => {
        const c = document.querySelectorAll('#chatBody .turn-chip')[a.i];
        const pop = c.querySelector('.chip-pop');
        return { open: c.classList.contains('open'), display: getComputedStyle(pop).display, rows: c.querySelectorAll('.pop-row').length };
      }, { i: i });
      return only;
    };
    const before = await popOf(stepsIdx);
    H.check(results, 'C7a 未点击时弹层不可见（display:none）',
      before.open === false && before.display === 'none', JSON.stringify(before));
    await page.evaluate(i => document.querySelectorAll('#chatBody .turn-chip')[i].click(), stepsIdx);
    const opened = await popOf(stepsIdx);
    H.check(results, 'C7b 点击后展开：.open 且弹层真的可见',
      opened.open === true && opened.display !== 'none', JSON.stringify(opened));

    // ── C8 弹层逐行：三行、全部 ✓、标题逐字对齐 todo 清单
    const stepChip = st.chips[stepsIdx];
    const texts = stepChip.rows.map(r => r.text).join(',');
    const marks = stepChip.rows.map(r => r.mark).join(',');
    H.check(results, 'C8a 步骤弹层恰好 3 行', stepChip.rows.length === 3, 'rows=' + stepChip.rows.length);
    H.check(results, 'C8b 收尾后三行全为已完成 ✓',
      stepChip.rows.every(r => /mk-done/.test(r.mark) && r.mark.indexOf('✓') > 0), marks);
    H.check(results, 'C8c 三行标题与模型自报清单逐字一致',
      texts === '创建探针文件,写入一行内容,汇报结果', texts);

    await page.evaluate(i => document.querySelectorAll('#chatBody .turn-chip')[i].click(), stepsIdx);
    const closed = await popOf(stepsIdx);
    H.check(results, 'C7c 再点一下收起', closed.open === false && closed.display === 'none', JSON.stringify(closed));

    // ── C9 刷新后从库里重建：芯片还在、还在同一行、不再有转圈
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(4000);
    const after = await waitFor(async () => {
      const s = await chipState(page);
      return { ok: s.chips.length === 2, s: s };
    }, 15000);
    const st2 = after.s || await chipState(page);
    H.check(results, 'C9a 刷新后两枚芯片由历史重建（不再依赖内存）',
      st2.chips.length === 2 && st2.foots === 1, labelsOf(st2.chips) + ' foots=' + st2.foots);
    H.check(results, 'C9b 刷新后标签与文案不变（步骤 3 / 3 · 1 个文件已修改）',
      labelsOf(st2.chips) === '步骤 3 / 3 || 1 个文件已修改', labelsOf(st2.chips));
    H.check(results, 'C9c 刷新后不再有任何转圈', st2.totalRun === 0, 'mk-run=' + st2.totalRun);

    // ── C10 第二轮：零工具、零文件改动 ⇒ 绝不新增芯片（无数据就不建行）
    const assistantsBefore = st2.assistants;
    const MSG2 = '芯片套件第二轮：只回一句话，不要调用任何工具';
    await installTrail(page);
    await page.fill('#chatInput', MSG2);
    await page.click('#btnSend');
    // 等假模型收到第五步（= 第二轮的纯文本回答），再留 3s 让 done 帧与历史重建落地：
    // 否则「芯片没变多」可能只是因为第二轮还没跑完，那是假通过。
    const r2 = await waitFor(async () => ({ ok: (await fakeSteps()).length >= 5 }), 60000, 500);
    H.check(results, 'C10a 第二轮真的走完（假模型按剧本直接文本收尾）', r2.ok,
      'steps=' + (await fakeSteps()).join(','));
    await page.waitForTimeout(3500);
    const st3 = await chipState(page);
    H.check(results, 'C10b 第二轮确实新画出了助手气泡（前提成立，不是没跑）',
      st3.assistants > assistantsBefore, 'assistants=' + st3.assistants + ' before=' + assistantsBefore);
    H.check(results, 'C10c 零 todo / 零改动的轮次不新增芯片也不多出脚部行',
      st3.chips.length === 2 && st3.foots === 1, labelsOf(st3.chips) + ' foots=' + st3.foots);

    // ── C11 二进制行渲染口径（真实套件里造不出二进制文件，直接驱动渲染器画进 detached 节点）
    const binRow = await page.evaluate(() => {
      const fns = window.__chipFnsForTest;
      const box = document.createElement('div');
      box.appendChild(fns.filePopRow({ path: 'a/b.bin', binary: true, additions: 0, deletions: 0, kind: 'added' }));
      box.appendChild(fns.filePopRow({ path: 'c.txt', binary: false, additions: 3, deletions: 2, kind: 'modified' }));
      const rows = Array.prototype.slice.call(box.querySelectorAll('.pop-row'));
      return rows.map(r => ({
        kind: r.querySelector('.pop-kind').className + '|' + r.querySelector('.pop-kind').textContent,
        path: r.querySelector('.pop-path').textContent,
        plus: (r.querySelector('.tc-plus') || {}).textContent || '',
        minus: (r.querySelector('.tc-minus') || {}).textContent || ''
      }));
    });
    H.check(results, 'C11a 二进制行画成 B 标记且不显示行数（行数本来就是假的）',
      binRow[0] && /pk-bin/.test(binRow[0].kind) && binRow[0].kind.endsWith('B') &&
      binRow[0].plus === '' && binRow[0].minus === '' && binRow[0].path === 'a/b.bin',
      JSON.stringify(binRow[0] || {}));
    H.check(results, 'C11b 修改行画成 M 标记并带 +3 -2',
      binRow[1] && /pk-mod/.test(binRow[1].kind) && binRow[1].plus === '+3' && binRow[1].minus === '-2',
      JSON.stringify(binRow[1] || {}));

    // ── C12 口径纯函数在真页面里成立（整表覆盖 + 收尾结算）
    const pure = await page.evaluate(() => {
      const fns = window.__chipFnsForTest;
      const mk = (todos) => [{ role: 'assistant', tool_calls: [{ id: 'a', function: { name: 'todo_write', arguments: JSON.stringify({ todos: todos }) } }] }];
      const a = fns.stepStats([{ status: 'completed' }, { status: 'in_progress' }, { status: 'pending' }], false);
      const b = fns.stepStats([{ status: 'completed' }, { status: 'in_progress' }, { status: 'pending' }], true);
      return {
        a: a.done + '/' + a.total,
        b: b.done + '/' + b.total,
        // 后写的清单整表覆盖先写的（todo_write 语义 = 全量提交，与后端 todo_ledger 同判据）
        last: fns.lastTurnTodos(mk([{ status: 'completed' }]).concat(mk([{ status: 'pending' }, { status: 'pending' }]))).length,
        // 解析不出清单时必须返回 null：解析失败 ≠ 0 步
        junk: fns.todosFromToolArgs('not json'),
        other: fns.lastTurnTodos([{ role: 'assistant', tool_calls: [{ id: 'b', function: { name: 'read_file', arguments: '{}' } }] }])
      };
    });
    H.check(results, 'C12a 进行中不结算=1/3，收尾结算=2/3',
      pure.a === '1/3' && pure.b === '2/3', pure.a + ' vs ' + pure.b);
    H.check(results, 'C12b 最后一次 todo_write 覆盖前面的清单', pure.last === 2, 'len=' + pure.last);
    H.check(results, 'C12c 解析不出清单返回 null（宁缺不假，不画 0 步芯片）',
      pure.junk === null && pure.other === null, JSON.stringify(pure));

    H.check(results, 'C13a 应用侧 console.error 为 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'C13b pageerror 为 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    console.log('[e2e] 异常：' + (e && e.message));
    results.push({ name: '脚本未抛异常', pass: false, detail: String(e && e.message) });
    if (browser) await H.finish(results, browser, 2);
    return;
  }
  await H.finish(results, browser);
})();
