// 本机没有 git 时「整类 git 入口一律不渲染」的浏览器级验证（真进程 + 真浏览器，git 被显式关掉）。
//
// 这一半为什么必须单独跑一次、而且要跑在**第一轮用过 git 之后**的那份库上：
//   有 git 的套件只能证明「入口画出来了并且点得动」；它证不了反面 ——
//   把判据写成 `if (d.git)` 之类漏一处，有 git 的那一轮照样全绿，而这正是商业用户最常见的那台机器
//   （没装 git 的同事）。所以这里用同一份数据目录重启服务（MOWEN_GIT_BIN=off），
//   让界面上既有「真留下了回退凭据的历史任务」，又有「本机现在跑不动 git」这个事实：
//   两个条件同时成立时，一枚 ↩ 都不许出现 —— 它点开的只会是 GIT_UNAVAILABLE。
//
// 断言清单（G 前缀 = git off）：
//   G1 后端 /workspace 把 git 报成明确的 false（不是 null：null 是「还没问到」，前端据此照常画）
//   G2 任务列表里每一行都在（历史没被删），但零枚 ↩ —— 数据侧有凭据、机器侧没 git，就得藏
//   G2b 同一行另外四枚按钮（明细/产物/调试/删除）全在：分清「闸门拦住了」与「整行没画出来」
//   G3 分支那一族芯片一枚不画：既没有真分支名，也**没有**「没有可用的本地分支」那句说明
//      （说明芯片是「初始化仓库」的入口位，在没装 git 的机器上把它画出来是引用户走一条死路）
//   G4 目录那一枚仍然在、仍然点得开（它不是 git 功能）：整类隐藏的边界不是「输入框下方全空」
//      G4b 弹出的确实是目录一支，路径与 /workspace 回包同源；G4c 一支里没混进任何 git 操作按钮
//   G5 轮末收据芯片仍画出文件明细，但每一行都不挂点击，且 title 写明「本机没有可用的 git」
//      —— 不能留一个点了只会报错的行，也不能把「为什么不能点」吞掉
//   G6 全程零 console.error / 零 pageerror（关闸门不该以抛错为代价）
//
// 用法：NODE_PATH=<managed node_modules> node e2e/verify_git_off_ui.js <WID>
// 环境：MOWEN_E2E_BASE 服务基址 · MOWEN_E2E_WS 该 worker 的工作目录
// 退出码：0=全通过 · 1=断言失败 · 2=环境/前置异常
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE;
const WID = process.argv[2];
const results = [];

(async () => {
  if (!WID || !BASE) {
    console.error('缺少 workerId / MOWEN_E2E_BASE');
    process.exitCode = 2;
    return;
  }

  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 2500 });
    // 再等一拍：/workspace 与 session-tasks 是两个并发请求，整类闸门读的是前者回包。
    // 不等齐就断言「没有 ↩」，可能只是「还没问到 git」的假绿。
    await page.waitForTimeout(2500);

    const ws = await page.evaluate(async id => {
      const r = await fetch('/api/ai/workers/' + id + '/workspace', { credentials: 'same-origin' });
      const j = await r.json();
      return { status: r.status, d: (j && j.data) || {} };
    }, WID);

    const dom = await page.evaluate(() => {
      const q = s => Array.prototype.slice.call(document.querySelectorAll(s));
      const rows = q('#sessionTaskList .task-row');
      const chips = q('#chatBody .turn-chip');
      const fileChip = chips.filter(c => {
        const lb = c.querySelector('.tc-label');
        return lb && /个文件已修改/.test(String(lb.textContent));
      })[0];
      // 走 click 而不是直接 add('open')：这一枚芯片的展开本身就是要验的接线之一，
      // 手改类名等于替产品把这一步做完了。
      if (fileChip) fileChip.click();
      const popRows = fileChip ? Array.prototype.slice.call(fileChip.querySelectorAll('.chip-pop .pop-row')) : [];
      const dirChip = q('#wsChips .ws-chip').filter(x => !x.classList.contains('ws-branch') && !x.classList.contains('ws-branch-none'))[0];
      // 目录芯片的点击必须真的发生：openBranchPop 的入口闸门（mode !== 'dir'）只有点下去才分得出
      // 「dir 一支放行」和「整段根本没绑事件」。
      if (dirChip) dirChip.click();
      const dir = document.querySelector('#branchPop .bp-dir-path');
      return {
        taskRows: rows.length,
        revertBtns: q('#sessionTaskList .revert-btn').length,
        branchChips: q('#wsChips .ws-branch').length,
        noneChips: q('#wsChips .ws-branch-none').length,
        dirChip: dirChip ? { text: String((dirChip.querySelector('.ws-text') || {}).textContent || ''), btn: !!dirChip.classList.contains('ws-chip-btn') } : null,
        popOpen: !!document.querySelector('#branchPop.open'),
        // 弹层里除了目录一支该有的东西，不许混进任何 git 操作行（新建/检出/初始化）
        popBranchActs: q('#branchPop .bp-create-btn, #branchPop .bp-init-ghost, #branchPop .bp-search').length,
        dirPath: dir ? String(dir.textContent) : '',
        fileChip: !!fileChip,
        rows: popRows.map(r => ({
          clickable: r.classList.contains('clickable'),
          title: String(r.title || ''),
          path: String((r.querySelector('.pop-path') || {}).textContent || '')
        }))
      };
    });

    H.check(results, 'G1 /workspace 把 git 报成明确的 false（null=还没问到，前端据此照常画）',
      ws.status === 200 && ws.d.git === false, JSON.stringify({ status: ws.status, git: ws.d.git, repo: ws.d.repo }));
    H.check(results, 'G2 任务行仍在但零枚 ↩（历史里确有回退凭据，本机却没 git ⇒ 整类不画）',
      dom.taskRows >= 2 && dom.revertBtns === 0, JSON.stringify(dom));
    // G2b 是同类的第二道闸：光看「↩ 数量为 0」分不清是「闸门拦住了」还是「这一行压根没画出来」。
    // 所以要求同一行的另外三枚按钮都在 —— 行渲染完整，唯独被拦的是 git 那一枚。
    const btns = await page.evaluate(() =>
      Array.prototype.slice.call(document.querySelectorAll('#sessionTaskList .task-row')).map(r => ({
        trace: !!r.querySelector('.trace-btn'),
        art: !!r.querySelector('.artifacts-btn'),
        debug: !!r.querySelector('.debug-btn'),
        revert: !!r.querySelector('.revert-btn'),
        del: !!r.querySelector('.tdel-btn')
      })));
    H.check(results, 'G2b 同一行的另外四枚按钮照旧全在（证明是闸门拦掉 ↩，不是整行没画）',
      btns.length >= 2 && btns.every(b => b.trace && b.art && b.debug && b.del && !b.revert), JSON.stringify(btns));
    H.check(results, 'G3 分支芯片与「没有可用的本地分支」说明芯片都不画（后者是 init 一支的入口位）',
      dom.branchChips === 0 && dom.noneChips === 0, JSON.stringify({ branchChips: dom.branchChips, noneChips: dom.noneChips }));
    H.check(results, 'G4 目录芯片仍在且带着可点样式（它不是 git 功能，整类隐藏不该把它一起吞了）',
      !!dom.dirChip && dom.dirChip.btn === true && dom.dirChip.text !== '', JSON.stringify(dom.dirChip));
    H.check(results, 'G4b 点开目录芯片真的弹出目录一支，路径与 /workspace 回包同源',
      dom.popOpen === true && dom.dirPath === String(ws.d.dir || ''), JSON.stringify({ popOpen: dom.popOpen, dirPath: dom.dirPath, apiDir: ws.d.dir }));
    H.check(results, 'G4c 目录一支里没有混进任何 git 操作（搜索框/创建分支/初始化两步流的按钮一个都不该在）',
      dom.popBranchActs === 0, JSON.stringify({ popBranchActs: dom.popBranchActs }));
    H.check(results, 'G5 收据芯片的文件明细仍画得出（历史事实不删），但每一行都不挂点击',
      dom.fileChip && dom.rows.length > 0 && dom.rows.every(r => r.clickable === false), JSON.stringify(dom.rows));
    H.check(results, 'G5b 不能点的每一行都在 title 里说明「本机没有可用的 git」',
      dom.rows.length > 0 && dom.rows.every(r => /本机没有可用的 git/.test(r.title)), JSON.stringify(dom.rows.map(r => r.title)));
    H.check(results, 'G6 零 console.error / 零 pageerror',
      h.errors.length === 0 && h.pageErrors.length === 0,
      JSON.stringify({ errors: h.errors.slice(0, 5), pageErrors: h.pageErrors.slice(0, 5) }));

    await H.finish(results, browser);
  } catch (e) {
    console.error('[e2e] 脚本异常：' + (e && e.stack ? e.stack : e));
    if (!results.some(r => !r.pass)) {
      H.check(results, '脚本未异常中断', false, String(e && e.message));
    }
    await H.finish(results, browser, 2);
  }
})();
