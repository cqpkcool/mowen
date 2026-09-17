// 验证：快捷模型选择器按 worker 配置的 LLM 端点请求 /v1/models，
// 子菜单正确显示下游返回的模型（而非「下游模型不可达」或空列表）。
const H = require('./lib/harness.js');
const path = require('path');

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8383';
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);

(async () => {
  let browser = null;
  let rc = 0;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const a = await H.openApp(browser, BASE, WID);

    // 打开快捷模型 popover
    await a.page.click('#btnQuickModel');
    await a.page.waitForSelector('#quickModelPopover:not([hidden])', { timeout: 5000 });
    check('快捷模型 popover 已打开', true);

    // 点击「模型」行，展开子菜单
    await a.page.click('#qmRowModel');
    await a.page.waitForSelector('#qmSubmenu:not([hidden])', { timeout: 5000 });

    // 等待探活完成并渲染选项（最多 10s，假模型本地几乎瞬时）
    await a.page.waitForSelector('#qmSubmenu .qm-sub-opt', { timeout: 10000 });

    const opts = await a.page.evaluate(() => {
      return Array.from(document.querySelectorAll('#qmSubmenu .qm-sub-opt')).map(el => ({
        name: el.querySelector('.qm-sub-name') ? el.querySelector('.qm-sub-name').textContent : el.textContent,
        sub: el.querySelector('.qm-sub-sub') ? el.querySelector('.qm-sub-sub').textContent : ''
      }));
    });
    const names = opts.map(o => o.name);
    check('子菜单显示下游模型选项', names.includes('fake-model-alpha') && names.includes('fake-model-beta'),
      'opts=' + JSON.stringify(names));
    check('未出现「下游模型不可达」空提示',
      (await a.page.$('#qmSubmenu .qm-sub-empty')) === null,
      JSON.stringify(opts));

    await a.page.screenshot({ path: path.join(__dirname, '.run', 'verify_quick_model.png'), fullPage: false });

    check('【硬指标】console.error = 0', a.h.errors.length === 0, a.h.errors.slice(0, 3).join(' | '));
    check('【硬指标】pageerror = 0', a.h.pageErrors.length === 0, a.h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    console.error('SCRIPT ERROR: ' + (e && e.message));
    rc = 2;
  } finally {
    await H.finish(results, browser, rc);
  }
})();
