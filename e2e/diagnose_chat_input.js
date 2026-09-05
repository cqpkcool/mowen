// diagnose_chat_input.js
// 诊断聊天输入框无法录入问题：检查 disabled/readonly/计算样式，并尝试输入。
const { chromium } = require('playwright');
const { shot, markFailure } = require('./lib/visual.js');

(async () => {
  const browser = await chromium.launch({
    executablePath: 'C:/Program Files/Google/Chrome/Application/chrome.exe',
    headless: true,
  });
  const page = await browser.newPage({ viewport: { width: 1280, height: 800 } });

  try {
    await page.goto('http://127.0.0.1:8080', { waitUntil: 'domcontentloaded', timeout: 15000 });
    await page.waitForTimeout(2500); // 等 boot + 自动选 worker

    const info = await page.evaluate(function () {
      const ta = document.getElementById('chatInput');
      if (!ta) return { error: 'chatInput not found' };
      const cs = window.getComputedStyle(ta);
      const rect = ta.getBoundingClientRect();
      return {
        tag: ta.tagName,
        disabled: ta.disabled,
        readOnly: ta.readOnly,
        value: ta.value,
        placeholder: ta.placeholder,
        hasFocus: document.activeElement === ta,
        rect: { x: rect.x, y: rect.y, width: rect.width, height: rect.height },
        styles: {
          color: cs.color,
          backgroundColor: cs.backgroundColor,
          caretColor: cs.caretColor,
          pointerEvents: cs.pointerEvents,
          userSelect: cs.userSelect,
          display: cs.display,
          visibility: cs.visibility,
          height: cs.height,
          minHeight: cs.minHeight,
          maxHeight: cs.maxHeight,
          padding: cs.padding,
          overflowY: cs.overflowY,
          zIndex: cs.zIndex,
        },
        parent: ta.parentElement ? ta.parentElement.className : null,
      };
    });
    console.log('=== chatInput state ===');
    console.log(JSON.stringify(info, null, 2));

    // 尝试聚焦并输入
    const ta = await page.$('#chatInput');
    await ta.click();
    await page.waitForTimeout(200);
    await ta.fill('测试输入123');
    await page.waitForTimeout(200);

    const after = await page.evaluate(function () {
      const ta = document.getElementById('chatInput');
      return { value: ta.value, hasFocus: document.activeElement === ta, disabled: ta.disabled, readOnly: ta.readOnly };
    });
    console.log('\n=== after type ===');
    console.log(JSON.stringify(after, null, 2));

    const savedShot = await shot(page, 'mowen_diagnose_input', { always: true });
    if (savedShot) console.log('\nscreenshot: ' + savedShot);
  } catch (e) {
    console.error('ERROR', e);
  } finally {
    await browser.close();
  }
})();
