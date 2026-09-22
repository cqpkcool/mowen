// 断言：画布节点压在「与它无关」的连线上时会告警，且告警的粒度与成因都对得上。
//
// 为什么要有这个检查（用户视角的原始问题）：
// 连线画在节点上方（.rf-cv-edges z-index 5 > .rf-cnode z-index 3），而卡片的左右端口正好落在
// 卡片竖直中线上 —— 一张卡片停在某条无关连线的直线段中间时，那条线从它的入端口穿到出端口，
// 读图的人会把它当成「这条流程经过了该节点」。这不是遮挡问题，是**连线关系被读错**。
// 所以压线时给卡片描琥珀虚线边 + 侧栏点名被压住的那条边。
//
// 跑真鼠标拖拽，量的都是真 DOM：
//   1) 基线：出厂画布（后端拓扑布局结果）上的压线集合与「已登记的那一处」完全一致，
//      多一处少一处都红（见下面 KNOWN_BASELINE 的注释）
//   2) 把一张卡片拖到某条无关连线的中点上 ⇒ 该卡片带 .rf-onedge，data-onedge 点名那条边，
//      且点名的文案与卡片自己渲染出的「节点徽标·任务说明」逐字对得上；侧栏同时出提示行
//   3) 边的两端节点不为「这条它自己参与的线」告警（判定必须排除自身端点，否则每条边两端都是假阳性）
//   4) 其余新亮的告警只能由被拖卡片自己的连线引起 —— 拖一张卡片只会挪它的边，
//      若某处告警点名了一条与它无关的边，说明判定被串改了
//   5) 关窗重开（重新 GET + 整幅重画）后结论不变；拖回原位后回到基线，且坐标确实落库
//   6) 兜底：全程无 pageerror / console.error，节点数与连线数不变（拖拽没误删、没误连）
//
// 退出码：0=全通过 · 1=断言失败
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

const API = () => BASE + '/api/ai/workers/' + encodeURIComponent(WID) + '/agentloop';

// 出厂默认画布上「已知的一处压线」：{ 卡片类型, 被压的边 = fromType→toType }。
//
// 这不是豁免表糊弄断言，而是本套件第一次跑就抓出来的真实结论：
// 默认 6 节点画布把 开始/模型/分支/压缩 排在同一行（y=134），卡片的左右端口在这行的中线上；
// 回喂边「上下文压缩 → 模型」的两个控制点与两端点 y 全等于该中线，于是它是一条**水平直线**，
// 从压缩的右端口绕出去、横穿整行、插进模型的左端口 —— 途中正好穿过「分支」卡片的两个端口。
// 也就是说：出厂画布自己就会被人读错连线关系，告警报得没错。
//
// 修法要么动后端拓扑布局（把回喂边的两端排到不同行），要么给回喂边做绕行路径 ——
// 两者都是独立工作项（后者在「未批」清单里），本套件不顺手改。这里把这一处钉成基线：
// 布局一改好，本断言会红着提醒把基线清空。
const KNOWN_BASELINE = [{ type: 'branch', edge: 'compact→model' }];

// 读一次画布：节点坐标 + 连线端点，供选点与「计数不变」兜底使用。
async function graph(page) {
  return page.evaluate(async u => {
    const d = (await (await fetch(u)).json()).data || {};
    return {
      nodes: (d.nodes || []).map(n => ({ id: n.id, type: n.type, x: n.posX, y: n.posY, desc: n.taskDesc || '' })),
      edges: (d.edges || []).map(e => ({ id: e.id, from: e.fromNode, to: e.toNode }))
    };
  }, API());
}

// 画布索引：节点 id → 卡片上真正渲染出的名字（徽标 + 任务说明），以及按该名字拼出的边标签。
// 断言里比较的标签全部由这里产出，绝不在测试里重写一遍 alNodeLabel —— 名字口径变了会自动跟上。
async function geomIndex(page, g) {
  return page.evaluate(gr => {
    const label = {}, type = {};
    document.querySelectorAll('.rf-cnode').forEach(el => {
      const id = el.getAttribute('data-nid');
      const b = el.querySelector('.rf-badge');
      const n = gr.nodes.find(x => x.id === id) || {};
      label[id] = (b ? b.textContent : (n.type || id)) + (n.desc ? '·' + n.desc : '');
      type[id] = n.type;
    });
    const edges = gr.edges.map(e => ({
      id: e.id, from: e.from, to: e.to,
      label: (label[e.from] || e.from) + '→' + (label[e.to] || e.to),
      key: (type[e.from] || e.from) + '→' + (type[e.to] || e.to)
    }));
    return { label, type, nodes: gr.nodes, edges };
  }, g);
}

// 在浏览器里算「把哪张卡片拖到哪条无关线上」，并一次性给出鼠标坐标。
// world→screen 直接读 .rf-cv-world 的 transform（translate + scale，transform-origin 0 0），
// 不在测试里重算一套布局，缩放/平移怎么变都跟得上。
// 压线的「线上哪一点」取自真实渲染出的 path.getPointAtLength()，而不是再抄一遍贝塞尔公式 ——
// 判定用的线形和被画的线形因此不可能漂移。
async function pickDrop(page, g, idx) {
  return page.evaluate(a => {
    const { gr, label } = a;
    const world = document.querySelector('.rf-cv-world');
    const vp = document.querySelector('[data-cv="viewport"]');
    if (!world || !vp) return { err: '找不到画布容器' };
    const tm = /translate\(([-\d.]+)px\s*,\s*([-\d.]+)px\)\s*scale\(([-\d.]+)\)/.exec(world.style.transform || '');
    if (!tm) return { err: '读不到 world transform：' + world.style.transform };
    const tx = parseFloat(tm[1]), ty = parseFloat(tm[2]), s = parseFloat(tm[3]);
    const vr = vp.getBoundingClientRect();
    const toScreenX = wx => vr.left + tx + wx * s;
    const toScreenY = wy => vr.top + ty + wy * s;

    const card = document.querySelector('.rf-cnode').getBoundingClientRect();
    const cardW = card.width / s, cardH = card.height / s;

    const pad = 60; // 鼠标落点离视口边缘留余量，免得拖出容器
    const cands = [];
    for (const e of gr.edges) {
      const p = document.querySelector('.rf-cv-edges path.rf-cv-edge[data-eid="' + e.id + '"]');
      if (!p || !p.getTotalLength) continue;
      const mid = p.getPointAtLength(p.getTotalLength() / 2);
      for (const n of gr.nodes) {
        if (n.id === e.from || n.id === e.to) continue; // 边的自身端点永不该告警
        const el = document.querySelector('.rf-cnode[data-nid="' + n.id + '"]');
        if (el && el.classList.contains('rf-onedge')) continue; // 基线里已压着的，换了测不出「变红」
        const cx = mid.x - cardW / 2, cy = mid.y - cardH / 2;
        // 卡片当前就已经压在这条线上：拖过去不算一次状态变化
        if (mid.x > n.x + 8 && mid.x < n.x + cardW - 8 && mid.y > n.y + 8 && mid.y < n.y + cardH - 8) continue;
        const grab = { x: toScreenX(n.x + cardW * 0.5), y: toScreenY(n.y + cardH * 0.25) };
        const dst = { x: toScreenX(cx + cardW * 0.5), y: toScreenY(cy + cardH * 0.25) };
        if (dst.x < vr.left + pad || dst.x > vr.right - pad || dst.y < vr.top + pad || dst.y > vr.bottom - pad) continue;
        cands.push({ edge: e, node: n, grab, dst, dist: Math.hypot(n.x - cx, n.y - cy) });
      }
    }
    if (!cands.length) return { err: '没有可用的「无关连线 + 卡片」组合（画布太小？）' };
    // 挑挪得最远的那一组：位移越大，「拖过去才压上」越不可能是原本就压着。
    cands.sort((a, b) => b.dist - a.dist);
    const c = cands[0];
    return {
      edgeId: c.edge.id, nodeId: c.node.id, fromId: c.edge.from, toId: c.edge.to,
      expectLabel: label[c.edge.from] + '→' + label[c.edge.to],
      origin: { x: c.node.x, y: c.node.y },
      grab: c.grab, dst: c.dst
    };
  }, { gr: g, label: idx.label });
}

async function onEdgeMap(page) {
  return page.evaluate(() => {
    const out = {};
    document.querySelectorAll('.rf-cnode').forEach(el => {
      out[el.getAttribute('data-nid')] = {
        warned: el.classList.contains('rf-onedge'),
        names: (el.getAttribute('data-onedge') || '').split(' / ').filter(Boolean),
        title: el.getAttribute('title') || ''
      };
    });
    return out;
  });
}

// 基线口径：{卡片类型, 边类型对} 的集合。用类型而不是 id 比较 —— 每次建 worker 都是新 id。
function overlapSet(m, idx) {
  const byEdge = {};
  idx.edges.forEach(e => { byEdge[e.label] = e; });
  const set = [];
  Object.keys(m).forEach(nid => {
    if (!m[nid].warned) return;
    m[nid].names.forEach(l => {
      const e = byEdge[l];
      set.push((idx.type[nid] || nid) + '|' + (e ? e.key : '?'));
    });
  });
  return set.sort();
}

const fmtSet = s => (s.length ? s.join(', ') : '（无）');

// 全局不变量：任何一次告警的 (卡片, 边) 都必须满足「该卡片不是这条边的两端」。
// 逐条 (卡片×它点名的边) 检查，而不是只查被拖那一条 —— 端点排除一旦被拿掉，
// 每条边的两端都会为自己参与的线告警，只有这个全局口径抓得住。
function selfEdgeHits(m, idx) {
  const byLabel = {};
  idx.edges.forEach(e => { byLabel[e.label] = e; });
  const bad = [];
  Object.keys(m).forEach(nid => {
    m[nid].names.forEach(l => {
      const e = byLabel[l];
      if (e && (e.from === nid || e.to === nid)) bad.push(idx.label[nid] + ' 为自己参与的边「' + l + '」告警');
    });
  });
  return bad;
}

const sideText = page => page.evaluate(() => {
  const s = document.querySelector('[data-cv="side"]');
  return s ? (s.innerText || '') : '';
});

// 压线判定变红时，把整幅几何打出来：谁的矩形、压住哪条边、边是哪两个端点。
// 没有这一行日志就得靠猜「是真穿模还是判定误报」，两种成因的修法完全相反。
function dumpGeom(g, idx) {
  console.log('  ── 画布几何 ──');
  g.nodes.forEach(n => {
    console.log('  node ' + n.id + ' type=' + n.type + ' @(' + n.x + ',' + n.y + ') 名=' + idx.label[n.id] +
      ' 矩形=[' + n.x + ',' + (n.x + 224) + ']×[' + n.y + ',' + (n.y + 88) + ']');
  });
  idx.edges.forEach(e => {
    console.log('  edge ' + e.id + ' ' + e.label + '  [' + e.key + ']  ' + e.from + ' → ' + e.to);
  });
}

// 真鼠标拖拽：按住卡片上部（避开左右端口），移到目标点松开。
async function dragTo(page, grab, dst) {
  await page.mouse.move(grab.x, grab.y);
  await page.mouse.down();
  const steps = 12;
  for (let i = 1; i <= steps; i++) {
    await page.mouse.move(grab.x + (dst.x - grab.x) * i / steps, grab.y + (dst.y - grab.y) * i / steps);
    await page.waitForTimeout(25);
  }
  await page.mouse.up();
  await page.waitForTimeout(350);
}

// 等坐标落库（PUT /positions 是异步的）
async function waitPos(page, nid, want) {
  for (let i = 0; i < 25; i++) {
    const g = await graph(page);
    const n = g.nodes.find(x => x.id === nid);
    if (n && Math.abs(n.x - want.x) < 20 && Math.abs(n.y - want.y) < 20) return n;
    await page.waitForTimeout(200);
  }
  return null;
}

(async () => {
  let browser = null;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const { page } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });

    const errs = [];
    page.on('pageerror', e => errs.push('pageerror: ' + e.message));
    page.on('console', m => { if (m.type() === 'error') errs.push('console.error: ' + m.text()); });

    await page.evaluate(id => window.openAgentLoopCanvas(id), WID);
    await page.waitForSelector('.rf-canvas-modal .rf-cnode', { timeout: 15000 });
    await page.waitForTimeout(600);

    const g0 = await graph(page);
    check('画布上节点/连线数量足以构成「无关连线」（≥3 节点且 ≥2 连线）',
      g0.nodes.length >= 3 && g0.edges.length >= 2,
      'nodes=' + g0.nodes.length + ' edges=' + g0.edges.length);

    const idx0 = await geomIndex(page, g0);

    // ── 1. 基线：出厂布局的压线集合必须恰好等于已登记的那一处
    const m0 = await onEdgeMap(page);
    const base = overlapSet(m0, idx0);
    const wantBase = KNOWN_BASELINE.map(k => k.type + '|' + k.edge).sort();
    check('出厂画布的压线集合与基线完全一致（既不多一处，也不少一处）',
      JSON.stringify(base) === JSON.stringify(wantBase),
      '实测=[' + fmtSet(base) + '] 基线=[' + fmtSet(wantBase) + ']');
    if (JSON.stringify(base) !== JSON.stringify(wantBase) || base.length) await dumpGeom(g0, idx0);

    const pick = await pickDrop(page, g0, idx0);
    check('能选出一次可拖的「卡片 × 无关连线」组合', !pick.err, pick.err || '');
    if (pick.err) { await H.finish(results, browser); process.exit(1); }

    console.log('  拖拽计划：节点 ' + pick.nodeId + ' 压到连线 ' + pick.edgeId +
      '（' + pick.expectLabel + '），原位 (' + pick.origin.x + ',' + pick.origin.y + ')');

    // ── 2. 拖到那条线的中点上 ⇒ 告警亮起并点名那条边
    await dragTo(page, pick.grab, pick.dst);

    const g1 = await graph(page);
    const idx1 = await geomIndex(page, g1);
    const m1 = await onEdgeMap(page);
    const hit = m1[pick.nodeId];
    check('拖到无关连线上后，该卡片出现压线描边 .rf-onedge', !!hit && hit.warned, JSON.stringify(hit));
    check('描边卡片用 data-onedge 点名被压住的那条连线',
      !!hit && hit.names.indexOf(pick.expectLabel) >= 0,
      'data-onedge=' + (hit ? hit.names.join(' / ') : '∅') + ' 期望含 ' + pick.expectLabel);
    check('卡片 title 解释「线在节点之上，不代表相连」',
      !!hit && hit.title.indexOf('不代表相连') >= 0, hit ? hit.title : '');

    const st1 = await sideText(page);
    check('侧栏「选中」区出现压线提示行', st1.indexOf('压在连线') >= 0, st1.replace(/\s+/g, ' ').slice(0, 220));
    check('侧栏提示点名的连线与 data-onedge 一致',
      st1.indexOf(pick.expectLabel) >= 0, '期望含：' + pick.expectLabel);

    // ── 3. 边的自身端点永不因「它参与的那条边」告警（基线 + 拖后 + 拖回，三幅快照一起查）
    const selfHits = selfEdgeHits(m0, idx0).concat(selfEdgeHits(m1, idx1));
    const endsNamed = [pick.fromId, pick.toId].filter(id => m1[id] && m1[id].names.indexOf(pick.expectLabel) >= 0);
    check('被压连线自己的两端不为这条线告警（判定排除了自身端点）',
      endsNamed.length === 0, endsNamed.map(id => id + '[' + m1[id].names.join(' / ') + ']').join(', '));

    // ── 4. 其它新亮的告警只准点名「与被拖卡片相关的边」：拖一张卡片只会挪它自己的连线
    const movedIds = idx1.edges.filter(e => e.from === pick.nodeId || e.to === pick.nodeId).map(e => e.label);
    const stranger = [];
    Object.keys(m1).forEach(nid => {
      if (!m1[nid].warned || nid === pick.nodeId) return;
      m1[nid].names.forEach(l => {
        if (movedIds.indexOf(l) < 0) stranger.push(nid + '(' + idx1.type[nid] + ')→[' + l + ']');
      });
    });
    check('新增告警全部由被拖卡片自己的连线引起（没有凭空多出的第三方边）',
      stranger.length === 0, stranger.join(', '));

    const n1 = g1.nodes.find(y => y.id === pick.nodeId);
    check('卡片确实被拖到了线上（坐标已变化）',
      !!n1 && (Math.abs(n1.x - pick.origin.x) > 20 || Math.abs(n1.y - pick.origin.y) > 20),
      JSON.stringify(n1));

    // ── 5. 关窗重开：告警是纯前端推导的，重新 GET + 整幅重画必须得出同一结论
    const closeX = await page.$('.rf-canvas-modal [data-al-close]');
    if (closeX) await closeX.click().catch(() => {});
    await page.waitForTimeout(300);
    await page.evaluate(id => window.openAgentLoopCanvas(id), WID);
    await page.waitForSelector('.rf-canvas-modal .rf-cnode', { timeout: 15000 });
    await page.waitForTimeout(500);
    const m2 = await onEdgeMap(page);
    check('重新打开画布后仍认定同一张卡片压线（判定不依赖拖拽那一帧）',
      !!(m2[pick.nodeId] && m2[pick.nodeId].names.indexOf(pick.expectLabel) >= 0),
      JSON.stringify(m2[pick.nodeId]));

    // ── 6. 拖回原位 ⇒ 回到基线
    // 重开后 fitView 可能因包围盒变了而改了缩放，位移量必须用「当前」scale，不能沿用拖过去时的旧值。
    const scaleNow = await page.evaluate(() => {
      const tm = /scale\(([-\d.]+)\)/.exec(document.querySelector('.rf-cv-world').style.transform || '');
      return tm ? parseFloat(tm[1]) : 1;
    });
    const now = (await graph(page)).nodes.find(y => y.id === pick.nodeId);
    const cur = await page.evaluate(o => {
      const el = document.querySelector('.rf-cnode[data-nid="' + o.nid + '"]');
      const r = el.getBoundingClientRect();
      return { x: r.left + r.width * 0.5, y: r.top + r.height * 0.25 };
    }, { nid: pick.nodeId });
    await dragTo(page, cur, {
      x: cur.x + (pick.origin.x - now.x) * scaleNow,
      y: cur.y + (pick.origin.y - now.y) * scaleNow
    });

    const g3 = await graph(page);
    const idx3 = await geomIndex(page, g3);
    const m3 = await onEdgeMap(page);
    check('拖回原位后该卡片不再为那条线告警',
      !!(m3[pick.nodeId] && m3[pick.nodeId].names.indexOf(pick.expectLabel) < 0),
      JSON.stringify(m3[pick.nodeId]));
    const back = overlapSet(m3, idx3);
    selfHits.push.apply(selfHits, selfEdgeHits(m3, idx3));
    check('三幅快照里没有任何卡片为「自己参与的边」告警（端点排除始终生效）',
      selfHits.length === 0, selfHits.slice(0, 4).join(' | '));
    check('拖回原位后压线集合回到出厂基线',
      JSON.stringify(back) === JSON.stringify(wantBase),
      '实测=[' + fmtSet(back) + '] 基线=[' + fmtSet(wantBase) + ']');
    const st3 = await sideText(page);
    check('侧栏压线提示行随之消失', st3.indexOf(pick.expectLabel) < 0, st3.replace(/\s+/g, ' ').slice(0, 220));
    const restored = await waitPos(page, pick.nodeId, pick.origin);
    check('原位坐标已落库（PUT /positions 生效）', !!restored,
      JSON.stringify(restored) + ' want=' + JSON.stringify(pick.origin));

    // ── 7. 逐元素兜底
    check('全程没有增删节点', g3.nodes.length === g0.nodes.length, g0.nodes.length + ' → ' + g3.nodes.length);
    check('全程没有增删连线（拖卡片不该连线）', g3.edges.length === g0.edges.length, g0.edges.length + ' → ' + g3.edges.length);
    check('无任何 pageerror / console.error', errs.length === 0, errs.slice(0, 5).join(' | '));

    await H.finish(results, browser);
    process.exit(results.some(r => !r.pass) ? 1 : 0);
  } catch (e) {
    console.error('FATAL:', e.message);
    if (browser) await browser.close().catch(() => {});
    process.exit(2);
  }
})();
