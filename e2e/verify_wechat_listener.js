// 验证【worker 编辑窗「微信」独立页签：监听启停 + 配置同页管理】：
//   0) 未启用时「微信」页签存在，监控行可见、按钮禁用（引导先开启并保存）、配置字段已渲染
//   1) weChatEnabled 时弹窗显示监听行与按钮
//   2) 点「启动监听」→ 按钮文案变「停止监听」、状态文案「监听运行中（本 worker 承接回复）」
//      且 GET /wechat/status 返回 running=true / mine=true / runningOn=WID
//   3) 点「停止监听」→ 文案「未启动」、GET status running=false
//   4) console.error = 0、pageerror = 0
//
// 用法： NODE_PATH=<managed node_modules> node e2e/verify_wechat_listener.js <WID>
// 环境： MOWEN_E2E_BASE 服务基址（WID 走 argv[2]、BASE 走环境变量）
const path = require('path');
const H = require(path.resolve(__dirname, 'lib/harness.js'));

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8369';
const WID = process.argv[2] || process.env.MOWEN_E2E_WID || '';
const results = [];

const statusOf = async (wid) => {
  const r = await fetch(BASE + '/api/ai/workers/' + wid + '/wechat/status');
  const j = await r.json();
  return (j && j.data) || {};
};

(async () => {
  if (!WID) { console.error('缺少 workerId'); process.exitCode = 2; return; }
  const browser = await H.launch();
  try {
    const { page, h } = await H.openApp(browser, BASE, WID);

    // ── 0) 未启用态：「微信」独立页签存在；切过去后监控行可见、按钮禁用、配置字段已渲染 ──
    await page.evaluate((id) => {
      const w = (window.S && window.S.worker)
        ? Object.assign({}, window.S.worker, { id: id })
        : { id: id, name: 'e2e-wechat' };
      window.openWorkerModal(w);
    }, WID);
    await page.waitForTimeout(400);

    const hasTab = await page.evaluate(() =>
      !!document.querySelector('#modalWorker .worker-tab[data-wtab="wechat"]'));
    H.check(results, '「微信」独立页签存在', hasTab);

    await page.evaluate(() => window.switchWorkerTab('wechat'));
    await page.waitForTimeout(200);

    const rowVisible0 = await page.evaluate(() => {
      const row = document.getElementById('wechatListenerRow');
      const panel = document.querySelector('#modalWorker [data-wtab-panel="wechat"]');
      return !!row && !!panel && panel.classList.contains('active');
    });
    H.check(results, '监控行在「微信」页签中可见', rowVisible0);

    const dis0 = await page.evaluate(() => {
      const b = document.getElementById('btnWechatToggle');
      return { disabled: !!b && b.disabled, txt: (b || {}).textContent || '' };
    });
    H.check(results, '未启用时按钮禁用（引导先开启并保存）',
      dis0.disabled && dis0.txt.indexOf('启动监听') >= 0, JSON.stringify(dis0));

    const cfgRendered = await page.evaluate(() =>
      !!document.getElementById('cfg_weChatEnabled') && !!document.getElementById('cfg_weChatMode'));
    H.check(results, '微信配置字段渲染在微信页签(cfg_weChatEnabled/cfg_weChatMode)', cfgRendered);

    // string 类型字段必须是文本框（曾落到 number 分支导致空值 Number("")=0 落库成脏值）；
    // 且默认回填 = 当前编辑的 worker（用户定稿：默认就用当前 worker id）。
    const targetField = await page.evaluate(() => {
      const el = document.getElementById('cfg_weChatTargetWorkerId');
      return el ? { type: el.type, value: el.value } : null;
    });
    H.check(results, '承接 worker 字段为文本框且默认回填当前 worker',
      !!targetField && targetField.type === 'text' && targetField.value === WID,
      JSON.stringify(targetField) + ' wid=' + WID);

    // 等价于在「微信」页签勾选启用微信 + 选 mock 模式并保存：
    // 直接 PUT worker.config（前端同样以 getter 名键 weChatEnabled/weChatMode 落库）。
    const putCfg = await fetch(BASE + '/api/ai/workers/' + WID, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        config: {
          weChatEnabled: true,
          weChatMode: 'mock',
          weChatPollIntervalMs: 2000,
          weChatAutoSend: true
        }
      })
    });
    H.check(results, '写入 worker 运行参数(微信启用+mock)成功',
      putCfg.ok, 'status=' + putCfg.status);

    // 打开 worker 编辑弹窗并切到「微信」页签。openWorkerModal 会按 wechatEnabled 渲染监控行并绑定按钮。
    await page.evaluate((id) => {
      const w = (window.S && window.S.worker)
        ? Object.assign({}, window.S.worker, { id: id, wechatEnabled: true })
        : { id: id, name: 'e2e-wechat', wechatEnabled: true };
      window.openWorkerModal(w);
      window.switchWorkerTab('wechat');
    }, WID);
    await page.waitForTimeout(800);

    const rowVisible = await page.evaluate(() => {
      const row = document.getElementById('wechatListenerRow');
      return !!row && getComputedStyle(row).display !== 'none';
    });
    H.check(results, '微信监听行在弹窗中可见(weChatEnabled=true)', rowVisible);

    H.check(results, '启动/停止按钮(#btnWechatToggle)存在',
      (await page.locator('#btnWechatToggle').count()) === 1);

    // 初始状态：未启动
    let st0 = await statusOf(WID);
    H.check(results, '初始 GET /wechat/status running=false',
      st0.running === false, JSON.stringify(st0));

    // ── 点「启动监听」──
    await page.evaluate(() => document.getElementById('btnWechatToggle').click());
    await page.waitForFunction(() => {
      const t = document.getElementById('wechatListenerStatus');
      return t && t.textContent.indexOf('监听运行中') >= 0;
    }, { timeout: 8000 }).catch(() => {});
    await page.waitForTimeout(300);

    const started = await page.evaluate(() => ({
      txt: (document.getElementById('wechatListenerStatus') || {}).textContent || '',
      btn: (document.getElementById('btnWechatToggle') || {}).textContent || ''
    }));
    H.check(results, '启动后状态文案=监听运行中(本 worker 承接回复)',
      started.txt.indexOf('监听运行中') >= 0, started.txt);
    H.check(results, '启动后按钮文案=停止监听',
      started.btn.indexOf('停止监听') >= 0, started.btn);

    let st1 = await statusOf(WID);
    H.check(results, '启动后 GET status running=true',
      st1.running === true, JSON.stringify(st1));
    H.check(results, '启动后 GET status mine=true',
      st1.mine === true, JSON.stringify(st1));
    H.check(results, '启动后 GET status runningOn=本 worker',
      st1.runningOn === WID, JSON.stringify(st1));

    // ── 点「停止监听」──
    await page.evaluate(() => document.getElementById('btnWechatToggle').click());
    await page.waitForFunction(() => {
      const t = document.getElementById('wechatListenerStatus');
      return t && t.textContent.indexOf('未启动') >= 0;
    }, { timeout: 8000 }).catch(() => {});
    await page.waitForTimeout(300);

    const stopped = await page.evaluate(() => ({
      txt: (document.getElementById('wechatListenerStatus') || {}).textContent || '',
      btn: (document.getElementById('btnWechatToggle') || {}).textContent || ''
    }));
    H.check(results, '停止后状态文案=未启动',
      stopped.txt.indexOf('未启动') >= 0, stopped.txt);
    H.check(results, '停止后按钮文案=启动监听',
      stopped.btn.indexOf('启动监听') >= 0, stopped.btn);

    let st2 = await statusOf(WID);
    H.check(results, '停止后 GET status running=false',
      st2.running === false, JSON.stringify(st2));

    H.check(results, 'console.error = 0', h.errors.length === 0, h.errors.slice(0, 3).join(' | '));
    H.check(results, 'pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } finally {
    await H.finish(results, browser);
  }
})();
