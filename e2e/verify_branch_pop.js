// 分支管理弹层的真浏览器验证：两枚芯片 → 弹层 → 检出/新建 → AI 初始化两步流，
// 最后以磁盘上的真仓库收口（.gitignore 里必须是被编辑过的那份）。
//
// 为什么这些断言非浏览器不可（围栏与 handler 测试各自都不够）：
//   ① 芯片点击 → 弹层打开：跨「事件接线 + CSS 类 + display 规则」三层的链，
//      静态围栏只钉两端都在，中间冒泡/选择器脱钩只有真渲染能暴露；
//   ② 搜索打字不吞焦点、列表只重建行段：paintBranchRows 的整页重绘 vs 局部分重建
//      是行为差异，DOM 上才看得出来（重画整个弹层时 input 会失焦）；
//   ③ 「新建并切换」「点行检出」之后芯片与列表**同时**换新读数：两处消费者同源，
//      任何一处漏刷新都是用户眼前的谎；
//   ④ 初始化一支的「所见即所得」：textarea 里改过的字要一路走到磁盘 ——
//      JS 编辑回写 → POST body → apply 落盘，handler 测试验了后端那半截，
//      前端那半截（p.gitignore = ta.value）只有真输入能证明；
//   ⑤ 半截流程不许污染 console：弹层每个失败分支都就地渲染，不该冒泡成未捕获异常；
//   ⑥ 目录一支的「切换工作目录」穿过的是原生目录选择弹窗：点条目 → 上级 → 选择，
//      三级 DOM 交互 + 选完之后的三处收口（芯片 / 文件面板 / 库里那份 workingDir），
//      任何一处漏掉都只在真界面上看得见（围栏只能钉语句在场）。
//
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
const H = require('./lib/harness.js');
const fs = require('fs');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE;
const PLAIN_DIR = process.env.MOWEN_PLAIN_DIR;
const SWITCH_DIR = process.env.MOWEN_SWITCH_DIR;
const WID_REPO = process.argv[2];
const WID_PLAIN = process.argv[3];

const R = [];
const ck = (name, pass, detail) => H.check(R, name, pass, detail);

// 用户在预览里改后的清单全文：B7 以「磁盘 == 这份」收口所见即所得。
// 别带 gitignore 注释行（# 开头）—— 已有文件时 mergeGitignore 会去重掉它们，测试会自己造红。
const EDITED = 'e2e-edited-ignore\nnode_modules\n';

// 路径比较的归一：反斜杠→正斜杠、去尾斜杠、大小写不敏感（盘符大小写两侧写法本就不同）。
const npath = (p) => String(p || '').replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();

// 目录芯片没有 ws-branch 类；分支那一枚在仓库/非仓库两态之间换类名，所以两个都列上。
const DIR_CHIP = '#wsChips .ws-chip:not(.ws-branch):not(.ws-branch-none)';
const BRANCH_CHIP = '#wsChips .ws-branch, #wsChips .ws-branch-none';

async function chipText(page, sel) {
  return page.evaluate(s => {
    const el = document.querySelector(s);
    if (!el) return null;
    const t = el.querySelector('.ws-text');
    return t ? t.textContent : null;
  }, sel);
}

async function popRows(page) {
  return page.evaluate(() => {
    const out = [];
    document.querySelectorAll('#bpList .bp-row').forEach(r => {
      out.push({
        name: (r.querySelector('.bp-row-name') || {}).textContent,
        cur: r.classList.contains('bp-row-cur'),
        off: r.classList.contains('bp-row-off'),
      });
    });
    return out;
  });
}

async function popOpen(page) {
  return page.evaluate(() => {
    const p = document.querySelector('#branchPop');
    if (!p) return { exists: false };
    return { exists: true, open: p.classList.contains('open'), display: getComputedStyle(p).display };
  });
}

async function waitChip(page, want, timeoutMs, sel) {
  const t0 = Date.now();
  while (Date.now() < t0 + (timeoutMs || 8000)) {
    const t = await chipText(page, sel || BRANCH_CHIP);
    if (t === want) return true;
    await page.waitForTimeout(250);
  }
  return false;
}

(async () => {
  let browser;
  try {
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID_REPO, { selectMs: 2500 });

    // ── A 支：真仓库（夹具 git init + main 上两个额外分支）
    ck('A0 分支芯片显示夹具分支 main', (await waitChip(page, 'main')) === true);

    await page.click(BRANCH_CHIP);
    await page.waitForTimeout(800);
    const opened = await popOpen(page);
    ck('A1 点芯片弹层真的显示（class+computed 双口径）',
      opened.open === true && opened.display === 'block', JSON.stringify(opened));

    let rows = await popRows(page);
    const names = rows.map(r => r.name).sort();
    ck('A2 列表含 refs 与 packed 分支', names.join(',') === 'dev,feat/old,main', names.join(','));
    const curRows = rows.filter(r => r.cur);
    ck('A3 只有当前分支打勾', curRows.length === 1 && curRows[0].name === 'main',
      JSON.stringify(curRows));

    // 搜索：打字只重绘行段，输入框保焦点与现值
    await page.fill('.bp-search', 'dev');
    await page.waitForTimeout(300);
    rows = await popRows(page);
    const focused = await page.evaluate(() =>
      document.activeElement && document.activeElement.classList.contains('bp-search')
      && document.activeElement.value);
    ck('A4 搜索过滤后只剩 dev 一行', rows.length === 1 && rows[0].name === 'dev',
      JSON.stringify(rows));
    ck('A5 打字后焦点仍在搜索框且值没被重绘吞掉', focused === 'dev', String(focused));
    await page.fill('.bp-search', '');
    await page.waitForTimeout(300);

    // 新建并切换：列表 + 芯片两处同时换新读数
    await page.click('.bp-new');
    await page.waitForSelector('.bp-create-input');
    await page.fill('.bp-create-input', 'e2e/new-br');
    await page.click('.bp-create-btn');
    const chipAfterCreate = await waitChip(page, 'e2e/new-br');
    await page.waitForTimeout(600);
    rows = await popRows(page);
    ck('A6 新建后芯片即显新分支（建完即切）', chipAfterCreate === true);
    ck('A7 弹层列表同步刷新且打勾跟到新分支',
      rows.length === 4 && rows.filter(r => r.cur).map(r => r.name).join() === 'e2e/new-br',
      JSON.stringify(rows));

    // 点行检出回 main：后端真的动了 HEAD
    const clicked = await page.evaluate(() => {
      const rs = Array.from(document.querySelectorAll('#bpList .bp-row'));
      const t = rs.find(r => (r.querySelector('.bp-row-name') || {}).textContent === 'main');
      if (!t) return false;
      t.click();
      return true;
    });
    ck('A8 非当前分支行可点（main 行存在）', clicked === true);
    ck('A9 点行后芯片切回 main', (await waitChip(page, 'main')) === true);

    // 点外面收起
    await page.waitForTimeout(400);
    await page.click('#chatInput');
    await page.waitForTimeout(400);
    const afterOut = await popOpen(page);
    ck('A10 点弹层外收起', afterOut.open === false && afterOut.display === 'none',
      JSON.stringify(afterOut));

    // ── B 支：非仓库 → AI 初始化两步流（假模型出预览 → 编辑 → 落盘）
    await page.evaluate(id => window.selectWorker(id), WID_PLAIN);
    await page.waitForTimeout(2500);
    ck('B1 非仓库画说明芯片', (await waitChip(page, '没有可用的本地分支')) === true);

    await page.click('#wsChips .ws-branch-none');
    await page.waitForTimeout(500);
    ck('B2 说明芯片点开是初始化一支',
      await page.evaluate(() => {
        const t = document.querySelector('#branchPop .bp-title');
        return !!t && t.textContent === '初始化本地仓库';
      }));
    ck('B3 第一步前磁盘上没有任何 git 痕迹',
      !fs.existsSync(path.join(PLAIN_DIR, '.git')) &&
      !fs.existsSync(path.join(PLAIN_DIR, '.gitignore')));

    await page.click('.bp-init-btn'); // 让 AI 生成忽略清单
    await page.waitForSelector('.bp-ignore-edit', { timeout: 15000 });
    const preEdit = await page.evaluate(() => document.querySelector('.bp-ignore-edit').value);
    ck('B4 假模型产出经 plan 变成可编辑预览', preEdit.length > 0, JSON.stringify(preEdit));

    // 真输入事件改预览：fill 触发 input → p.gitignore 回写（所见即所得的前半截）
    await page.fill('.bp-ignore-edit', EDITED);
    await page.click('.bp-init-btn'); // 此时同一类名的按钮已是「确认初始化」
    const gone = await page.waitForFunction(() => {
      const p = document.querySelector('#branchPop');
      return p && !p.classList.contains('open');
    }, { timeout: 20000 }).then(() => true).catch(() => false);
    ck('B5 apply 成功后弹层自动收起', gone === true);
    ck('B6 收尾后芯片报出 init 分支', (await waitChip(page, 'main', 12000)) === true);

    // 落盘真相：被编辑过的那份，一字不差
    const giPath = path.join(PLAIN_DIR, '.gitignore');
    const onDisk = fs.existsSync(giPath) ? fs.readFileSync(giPath, 'utf8') : '';
    ck('B7 磁盘上的 .gitignore 就是编辑后的预览（apply 忠实落盘）',
      onDisk.indexOf('e2e-edited-ignore') >= 0 && onDisk.indexOf(EDITED.trim()) >= 0,
      JSON.stringify(onDisk));
    ck('B8 初始化真的建出了仓库（.git 已在磁盘上）',
      fs.existsSync(path.join(PLAIN_DIR, '.git')));

    // ── D 支：目录芯片一支（打开目录 / 切换工作目录），仍在 plain 员工上做完整一趟
    await page.click(DIR_CHIP);
    await page.waitForTimeout(500);
    const dirPop = await page.evaluate(() => {
      const p = document.querySelector('#branchPop');
      const t = p && p.querySelector('.bp-title');
      const line = p && p.querySelector('.bp-dir-path');
      return {
        open: !!(p && p.classList.contains('open')),
        title: t ? t.textContent : '',
        path: line ? line.textContent : '',
        btns: Array.from(document.querySelectorAll('#branchPop .bp-dir-btn')).map(b => b.textContent),
      };
    });
    ck('D1 目录芯片点开的是「工作目录」一支（不是分支列表、也不是初始化向导）',
      dirPop.open === true && dirPop.title === '工作目录', JSON.stringify(dirPop));
    ck('D2 弹层显示的路径就是芯片报的那个工作目录',
      npath(dirPop.path) === npath(PLAIN_DIR), JSON.stringify({ shown: dirPop.path, want: PLAIN_DIR }));
    ck('D3 两个动作都在（打开 / 切换）',
      dirPop.btns.length === 2 && dirPop.btns[0].indexOf('资源管理器') >= 0 && dirPop.btns[1].indexOf('切换') >= 0,
      JSON.stringify(dirPop.btns));

    // 「打开目录」走既有 POST /:id/files/open：真 spawn explorer.exe，这里验的是链路通不通
    // （断了的表现是 404 → 就地一条 bp-err，或干脆点了没反应）。
    await page.locator('#branchPop .bp-dir-btn').first().click();
    await page.waitForTimeout(1000);
    ck('D4 打开目录没有就地报错（/files/open 真的走通）',
      (await page.evaluate(() => {
        const e = document.querySelector('#branchPop .bp-err');
        return e ? e.textContent : '';
      })) === '');

    // 切换：弹出的是原生目录选择弹窗，要点「上级」再点兄弟条目，最后按「选择」。
    await page.locator('#branchPop .bp-dir-btn').nth(1).click();
    const maskShown = await page.waitForSelector('.wp-mask', { timeout: 5000 })
      .then(() => true).catch(() => false);
    ck('D5 点「切换到其他目录」弹出目录选择器', maskShown === true);
    const startPath = await page.evaluate(() => {
      const e = document.querySelector('#wpCurrent');
      return e ? e.textContent : '';
    });
    ck('D6 选择器起步就落在当前工作目录（不是随便一个默认位置）',
      npath(startPath) === npath(PLAIN_DIR), JSON.stringify({ startPath, want: PLAIN_DIR }));

    await page.click('#wpUp');
    await page.waitForTimeout(1200);
    const picked = await page.evaluate(() => {
      const rows = Array.from(document.querySelectorAll('.wp-item'));
      const t = rows.find(r => (r.querySelector('span') || {}).textContent === 'switched');
      if (!t) return false;
      t.click();
      return true;
    });
    ck('D7 上级目录列得出并点中夹具的 switched 目录', picked === true);
    await page.waitForTimeout(1200);
    await page.click('#wpOk');

    const popClosed = await page.waitForFunction(() => {
      const p = document.querySelector('#branchPop');
      return p && !p.classList.contains('open');
    }, { timeout: 15000 }).then(() => true).catch(() => false);
    ck('D8 切换成功后弹层自动收起', popClosed === true);
    ck('D9 目录芯片即显新目录名', (await waitChip(page, 'switched', 12000, DIR_CHIP)) === true);

    // 面板不再显示路径行：改以「列出的内容真的换成了新目录的」收口——
    // 正向要见到新目录夹具标记，负向要旧目录的 b.txt 消失，两边都成立才算跟上了。
    const panelMoved = await page.waitForFunction(() => {
      const names = Array.from(document.querySelectorAll('#fileList .fname span')).map(s => s.textContent);
      return names.includes('switched-here.txt') && !names.includes('b.txt');
    }, { timeout: 15000 }).then(() => true).catch(() => false);
    ck('D10 文件面板跟着落到新目录（列出新目录夹具、旧目录文件已不见）', panelMoved === true,
      panelMoved ? '' : 'want=' + SWITCH_DIR + ' fileList=' + JSON.stringify(
        await page.evaluate(() => Array.from(document.querySelectorAll('#fileList .fname span')).map(s => s.textContent))));
    ck('D11 分支芯片改读新目录：新目录不是仓库 → 说明芯片',
      (await chipText(page, BRANCH_CHIP)) === '没有可用的本地分支');

    // 收口到库：只改内存缓存的话，刷新页面就回到旧目录 —— 芯片/面板当时都是对的。
    const persisted = await fetch(BASE + '/api/ai/workers').then(r => r.json()).then(j => {
      const list = (j && j.data) || j || [];
      const w = (Array.isArray(list) ? list : []).find(x => x && x.id === WID_PLAIN);
      return w ? (w.workingDir || w.working_dir || '') : '';
    }).catch(() => '');
    ck('D12 库里那份 workingDir 真的换了（持久化，不只是内存）',
      npath(persisted) === npath(SWITCH_DIR), JSON.stringify({ persisted, want: SWITCH_DIR }));

    // ── C：全程零未捕获异常 / 零 console.error
    ck('C1 应用侧 console.error 为 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    ck('C2 应用侧 pageerror 为 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    console.log('  ABORT  ' + (e && e.stack || e));
    process.exitCode = 2;
  } finally {
    await H.finish(R, browser);
  }
})();
