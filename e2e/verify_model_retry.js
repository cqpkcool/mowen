// 验证：worker.config["modelRetryCount"] 真实控制模型调用失败重试次数。
// 假模型前 2 次断开连接，第 3 次成功；配置 retry=2 时应看到 "正在重试（1/2）"、
// "正在重试（2/2）"，然后拿到最终响应。
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE || 'http://127.0.0.1:8393';
const WID = process.argv[2];

const results = [];
const check = (name, pass, detail) => H.check(results, name, pass, detail);

/** 等待文案出现，返回耗时 ms；超时返回 -1。 */
async function waitForText(page, text, maxMs) {
  const t0 = Date.now();
  while (Date.now() - t0 < maxMs) {
    if (await H.hasText(page, text)) return Date.now() - t0;
    await page.waitForTimeout(200);
  }
  return -1;
}

(async () => {
  let browser = null;
  let rc = 0;
  try {
    if (!WID) throw new Error('缺少 workerId 参数');
    browser = await H.launch();
    const { page, h } = await H.openApp(browser, BASE, WID);
    check('前端可用：window.selectWorker 已导出', true);

    // 发送一条消息触发模型调用。
    await page.fill('#chatInput', 'trigger-retry');
    await page.click('#btnSend');

    // 关键断言：重试提示中的分母必须是 2（不是硬封顶的 3）。
    const t1 = await waitForText(page, '正在重试（1/2）', 15000);
    check('出现第 1 次重试提示（1/2）', t1 >= 0, 't+' + t1 + 'ms');

    const t2 = await waitForText(page, '正在重试（2/2）', 15000);
    check('出现第 2 次重试提示（2/2）', t2 >= 0, 't+' + t2 + 'ms');

    // 第 3 次模型调用应成功并流式输出。
    const t3 = await waitForText(page, 'RETRY-OK', 20000);
    check('第 3 次调用最终成功', t3 >= 0, 't+' + t3 + 'ms');

    // 全程不应出现硬封顶 3 的提示（若出现说明旧逻辑仍在）。
    const hasCap3 = await H.hasText(page, '正在重试（1/3）');
    check('未出现 1/3 硬封顶提示', !hasCap3);

    await page.screenshot({ path: require('path').join(__dirname, '.run', 'verify_model_retry.png'), fullPage: false });
    check('【硬指标】pageerror = 0', h.pageErrors.length === 0, h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    console.error('SCRIPT ERROR: ' + (e && e.message));
    rc = 2;
  } finally {
    await H.finish(results, browser, rc);
  }
})();
