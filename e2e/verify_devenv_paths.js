// 断言：全局配置弹窗「开发环境」页签 —— 5 个工具链路径是 5 行「标签 + 输入 + 选择文件」。
//
// 守护的硬指标：
//   1) 旧形态不可回流：cfg_mavenPath / cfg_goPath / cfg_pythonPath / cfg_javaPath / cfg_nodePath
//      五个 schema 独立 input 不再渲染（回归=有人把路径组改回逐项渲染）；
//   2) #devEnvPaths 是 5 行结构，每行都有输入框与右侧「选择文件」按钮（2026-10-31 用户裁定：
//      凡是录入路径的地方右侧都要有选择按钮），打开弹窗即按 config 现值回填；
//   3) 保存：逐行写入 → 点保存 → GET /api/ai/config 的 values 里 5 个 key 逐项落库；重开回显一致；
//   4) 选择按钮真的接线：点 Maven 那枚 → 选择器（.wp-mask）弹出且标题点名该行；取消后输入不变；
//   5) 「检测本机环境并填充」：点击后 5 行结构仍在，且 envDesc 被整段填充
//      （后端 ComposeDevEnvDesc 恒产出非空说明）。
//
// 退出码：0=全通过 · 1=断言失败
const H = require('./lib/harness.js');

const BASE = process.env.MOWEN_E2E_BASE;

// 固定行序（与 14b 分片 DEVENV_PATH_FIELDS 一致）
const LABELS = ['Maven', 'Go', 'Python', 'Java', 'Node.js'];
const KEYS = ['mavenPath', 'goPath', 'pythonPath', 'javaPath', 'nodePath'];

const results = [];
const check = (name, pass, detail) => H.check(results, name, !!pass, detail || '');

/** 打开全局配置弹窗并切到「开发环境」页签，等 5 行回填完成。 */
async function openDevEnv(page) {
  await page.click('#tsMenuBtn');
  await page.waitForTimeout(250);
  await page.click('#tsMenuBasicInfo');
  await page.waitForFunction(() => {
    const m = document.getElementById('modalBasicInfo');
    return m && !m.hidden && m.querySelector('.modal-box').getBoundingClientRect().width > 100;
  }, null, { timeout: 15000 });
  // 等异步 loadGlobalConfig 渲染完（5 行都在才算就绪）
  await page.waitForFunction(keys => {
    const host = document.getElementById('devEnvPaths');
    if (!host) return false;
    return keys.every(k => host.querySelector('[data-devenv-key="' + k + '"]'));
  }, KEYS, { timeout: 15000 });
  await page.evaluate(() => {
    if (typeof window.switchGlobalCat === 'function') window.switchGlobalCat('devenv');
  });
  await page.waitForTimeout(300);
}

/** 读 5 行现值 → { mavenPath: ..., ... }。 */
function readRows(page) {
  return page.evaluate(keys => {
    const out = {};
    keys.forEach(k => {
      const el = document.querySelector('#devEnvPaths [data-devenv-key="' + k + '"]');
      out[k] = el ? String(el.value || '') : null;
    });
    return out;
  }, KEYS);
}

(async () => {
  const WID = process.argv[2];
  let browser = null;
  try {
    browser = await H.launch();
    const a = await H.openApp(browser, BASE, WID, { settleMs: 3000, selectMs: 1500 });
    const page = a.page;

    // ── T1/T2 打开弹窗：旧 input 消失、5 行结构与选择按钮在场
    await openDevEnv(page);
    const shape = await page.evaluate(keys => {
      const host = document.getElementById('devEnvPaths');
      const rows = host ? host.querySelectorAll('[data-devenv-key]') : [];
      const picks = host ? host.querySelectorAll('[data-devenv-pick]') : [];
      return {
        oldInputs: ['mavenPath', 'goPath', 'pythonPath', 'javaPath', 'nodePath']
          .filter(k => document.getElementById('cfg_' + k)).length,
        hostShown: !!host,
        rowCount: rows.length,
        pickCount: picks.length,
        rowKeys: Array.from(rows).map(r => r.getAttribute('data-devenv-key')),
        labels: Array.from(host ? host.querySelectorAll('.devenv-label') : []).map(x => x.textContent),
        envDescInput: !!document.getElementById('cfg_envDesc')
      };
    }, KEYS);
    check('T1 旧形态不可回流：5 个独立路径 input 全部消失', shape.oldInputs === 0, JSON.stringify(shape));
    check('T2a 五行路径结构在场（5 输入 + 5 选择按钮，标签顺序固定）',
      shape.hostShown && shape.rowCount === 5 && shape.pickCount === 5 &&
      JSON.stringify(shape.rowKeys) === JSON.stringify(KEYS) &&
      JSON.stringify(shape.labels) === JSON.stringify(LABELS),
      JSON.stringify(shape));
    check('T2b envDesc 仍是 schema 渲染的独立字段', shape.envDescInput);

    // ── T3 保存：逐行填路径 → 保存 → 落库 + 回显
    const want = {
      mavenPath: 'D:\\tools\\maven\\bin\\mvn.cmd',
      goPath: 'C:\\Program Files\\Go\\bin\\go.exe',
      pythonPath: 'F:\\Program\\anaconda3\\python.exe',
      javaPath: 'C:\\Program Files\\Java\\jdk-17\\bin\\java.exe',
      nodePath: 'C:\\Users\\alen\\.nvmd\\bin\\node.exe'
    };
    for (const k of KEYS) {
      await page.fill('#devEnvPaths [data-devenv-key="' + k + '"]', want[k]);
    }
    await page.click('#biSave');
    await page.waitForFunction(() => {
      const m = document.getElementById('modalBasicInfo');
      return m && m.hidden;
    }, null, { timeout: 20000 });
    // 后端落库核验（走页面内 fetch，免鉴权口径与前端一致）
    const saved = await page.evaluate(() =>
      fetch('/api/ai/config').then(r => r.json()).then(d => d.values || d.data && d.data.values || {}));
    const badSave = KEYS.filter(k => String(saved[k] || '') !== want[k]);
    check('T3a 保存后 5 个 config key 逐项落库', badSave.length === 0,
      JSON.stringify({ bad: badSave, got: KEYS.map(k => saved[k]) }));
    // 重开弹窗：回显与所填一致
    await openDevEnv(page);
    const got1 = await readRows(page);
    const badEcho = KEYS.filter(k => got1[k] !== want[k]);
    check('T3b 重开弹窗回显与所填一致', badEcho.length === 0, JSON.stringify(got1));

    // ── T4 选择按钮接线：点 Maven 那枚 → 选择器弹出且标题点名该行；取消后输入不变
    await page.click('#devEnvPaths [data-devenv-pick="mavenPath"]');
    const picker = await page.evaluate(() => {
      const mask = document.querySelector('.wp-mask');
      const head = mask ? mask.querySelector('.wp-head span') : null;
      return { shown: !!mask, title: head ? head.textContent : '' };
    });
    check('T4a 点「选择文件」弹出选择器，标题点名该行', picker.shown && picker.title === '选择 Maven',
      JSON.stringify(picker));
    await page.waitForTimeout(600); // 让浏览请求落定，再取消
    await page.click('.wp-mask #wpCancel');
    const afterCancel = await page.evaluate(() =>
      String((document.querySelector('#devEnvPaths [data-devenv-key="mavenPath"]') || {}).value || ''));
    check('T4b 取消选择不改输入值', afterCancel === want.mavenPath, afterCancel);

    // ── T5 检测按钮：填充后 5 行结构仍在 + envDesc 整段生成
    await page.click('#devEnvDetect');
    await page.waitForFunction(() => {
      const b = document.getElementById('devEnvDetect');
      return b && !b.disabled && b.textContent === '检测本机环境并填充';
    }, null, { timeout: 30000 });
    const after = await page.evaluate(keys => ({
      rows: keys.every(k => document.querySelector('#devEnvPaths [data-devenv-key="' + k + '"]')),
      desc: String((document.getElementById('cfg_envDesc') || {}).value || '')
    }), KEYS);
    check('T5a 检测后 5 行路径结构仍在', after.rows);
    check('T5b 检测后「开发环境说明」被整段填充', after.desc.trim().length > 0,
      after.desc.slice(0, 60));

    const appErrors = a.h.errors.filter(t => !/(400|404|409|500) \(/.test(t));
    check('T6 【硬指标】console.error = 0（放行故意打的 4xx/5xx 资源日志）',
      appErrors.length === 0, appErrors.slice(0, 3).join(' | '));
    check('T7 【硬指标】pageerror = 0', a.h.pageErrors.length === 0, a.h.pageErrors.slice(0, 3).join(' | '));
  } catch (e) {
    console.log('[e2e] 异常：' + (e && e.message));
    results.push({ name: '脚本未抛异常', pass: false, detail: String(e && e.message) });
    if (browser) await H.finish(results, browser, 2);
    process.exitCode = 2;
    return;
  }
  process.exitCode = await H.finish(results, browser);
})();
