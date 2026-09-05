/**
 * e2e/lib/visual.js — 视觉快照（软告警）+ 截图治理基础设施。
 *
 * 【为什么自己写 PNG 编解码】
 *   mowen-go 的 e2e 是裸 node 脚本（require('playwright')），没有 @playwright/test 的
 *   toHaveScreenshot，环境里也没有 pngjs / pixelmatch（Playwright 1.62.1 把依赖全打进
 *   utilsBundle，不对外暴露）。为保持「零新增依赖」，这里用 node 内置 zlib 手写
 *   PNG 解码（inflate + 反 filter）与编码（deflate + CRC32）。
 *
 * 【设计原则（对齐 hermes-agent 的 expectVisualSnapshot）】
 *   1. 软告警：视觉不一致只 console.warn + 产出三张图，**绝不 exit(1)** —— 像素抖动
 *      不该卡住 PR，但 diff 图必须落盘供人看。
 *   2. 固定视口：截图前强制 setViewportSize，否则窗口管理器/默认尺寸会让基线永远对不上。
 *   3. 等覆盖层散去：借 hermes 的 elementFromPoint 思路——仅 waitForSelector 可见是假绿，
 *      元素可能仍被 modal/overlay 盖着（mowen-go 有 #cmConfirm / #testRunModal 等）。
 *
 * 用法：
 *   const { captureVisual, markFailure, shot } = require('./lib/visual');
 *   await captureVisual(page, { name: 'committee-panel' });
 *   // UPDATE_VISUAL=1  → 写基线；FULL_SHOTS=1 → 全量存图
 */

const fs = require('fs');
const path = require('path');
const zlib = require('zlib');

const ROOT = path.resolve(__dirname, '..', '..');

// ─── 默认配置（可用 setVisualOptions 覆盖） ───────────────────────────────
const DEFAULTS = {
  baselineDir: path.join(ROOT, 'e2e', 'visual-baselines'),
  outputDir: path.join(ROOT, 'tmp', 'visual'),
  shotsDir: path.join(ROOT, 'tmp', 'shots'),
  width: 1280,
  height: 800,
  /** 单通道容差（0-255）。hermes 用 51，可过滤抗锯齿/字体渲染微差。 */
  threshold: 51,
  /** 像素不一致比例阈值，超过才算 diff（1%）。 */
  mismatchTolerance: 0.01,
  /** 覆盖层检测 / 渲染稳定的超时。 */
  timeoutMs: 10000,
  /** 截图前是否剥离密钥与本地路径。 */
  scrub: true,
  /** 是否等待覆盖层散去。 */
  waitNoOverlay: true,
};

let OPTIONS = Object.assign({}, DEFAULTS);
let _failed = false;

/**
 * 待定截图缓冲：shot() 默认只截到内存，等进程退出时再决定要不要写盘。
 *
 * 【为什么用「退出码」而不是要求每个脚本手动 markFailure()】
 *   最初的设计是让脚本在失败处调 markFailure()。但 mowen-go 的 e2e 有近 30 个
 *   独立脚本，失败判定形态各异（有的走 rec()，有的直接 process.exit(2)，
 *   有的靠顶层 catch），逐个接既脆弱又容易漏——一旦漏接，结果就是
 *   「测试挂了但一张证据图都没有」，比原来更糟。
 *   改成在 process.on('exit') 里读退出码，对**所有脚本天然生效，零接入成本**：
 *     退出码 != 0  → 落盘（失败证据）
 *     退出码 == 0  → 丢弃（通过就不需要图，FULL_SHOTS=1 可强制保留）
 */
const _pendingShots = [];
let _exitHookInstalled = false;

function installExitHook() {
  if (_exitHookInstalled) return;
  _exitHookInstalled = true;
  process.on('exit', (code) => {
    const shouldPersist = code !== 0 || _failed || process.env.FULL_SHOTS === '1';
    if (!shouldPersist) {
      _pendingShots.length = 0; // 通过 → 丢弃，不写盘
      return;
    }
    for (const item of _pendingShots) {
      try {
        ensureDir(path.dirname(item.outPath));
        fs.writeFileSync(item.outPath, item.buffer);
        console.log('[shot] 失败证据已存图 ' + path.relative(ROOT, item.outPath));
      } catch (e) {
        /* 退出阶段不因写图失败影响退出码 */
      }
    }
    _pendingShots.length = 0;
  });
}

function setVisualOptions(overrides) {
  OPTIONS = Object.assign({}, OPTIONS, overrides || {});
  return OPTIONS;
}

function getVisualOptions() {
  return Object.assign({}, OPTIONS);
}

/** 标记「本用例已失败」，之后 shot() 会自动存图（B 档：失败才存图）。 */
function markFailure() {
  _failed = true;
}
function resetFailure() {
  _failed = false;
}

function ensureDir(dir) {
  fs.mkdirSync(dir, { recursive: true });
}

// ─── PNG：CRC32 ─────────────────────────────────────────────────────────

const CRC_TABLE = (() => {
  const table = new Int32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) {
      c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    }
    table[n] = c;
  }
  return table;
})();

function crc32(buf) {
  let c = 0xffffffff;
  for (let i = 0; i < buf.length; i++) {
    c = CRC_TABLE[(c ^ buf[i]) & 0xff] ^ (c >>> 8);
  }
  return (c ^ 0xffffffff) >>> 0;
}

function pngChunk(type, data) {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length, 0);
  const typeBuf = Buffer.from(type, 'ascii');
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(Buffer.concat([typeBuf, data])), 0);
  return Buffer.concat([len, typeBuf, data, crc]);
}

// ─── PNG：解码 ───────────────────────────────────────────────────────────

const PNG_SIG = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

/** @returns {{width:number,height:number,data:Buffer}} data 恒为 RGBA */
function decodePNG(buf) {
  if (buf.length < 8 || !buf.subarray(0, 8).equals(PNG_SIG)) {
    throw new Error('不是合法的 PNG（签名不匹配）');
  }

  let off = 8;
  let width = 0;
  let height = 0;
  let bitDepth = 0;
  let colorType = 0;
  let interlace = 0;
  const idatParts = [];

  while (off + 8 <= buf.length) {
    const len = buf.readUInt32BE(off);
    const type = buf.toString('ascii', off + 4, off + 8);
    const dataStart = off + 8;
    const dataEnd = dataStart + len;
    if (dataEnd + 4 > buf.length) break;
    const data = buf.subarray(dataStart, dataEnd);

    if (type === 'IHDR') {
      if (len < 13) throw new Error('IHDR 长度不足');
      width = data.readUInt32BE(0);
      height = data.readUInt32BE(4);
      bitDepth = data[8];
      colorType = data[9];
      interlace = data[12];
    } else if (type === 'IDAT') {
      idatParts.push(data);
    } else if (type === 'IEND') {
      break;
    }
    off = dataEnd + 4; // 跳过 CRC
  }

  if (!width || !height) throw new Error('PNG 缺少有效 IHDR');
  if (bitDepth !== 8) throw new Error('仅支持 8bit PNG，当前 bitDepth=' + bitDepth);
  if (interlace !== 0) throw new Error('不支持隔行扫描 PNG');
  if (colorType === 3) throw new Error('不支持调色板 PNG（colorType=3）');

  const channels = { 0: 1, 2: 3, 4: 2, 6: 4 }[colorType];
  if (!channels) throw new Error('不支持的 colorType=' + colorType);

  const raw = zlib.inflateSync(Buffer.concat(idatParts));
  const pixels = unfilter(raw, width, height, channels);
  return { width, height, data: toRGBA(pixels, width, height, colorType) };
}

function paeth(a, b, c) {
  const p = a + b - c;
  const pa = Math.abs(p - a);
  const pb = Math.abs(p - b);
  const pc = Math.abs(p - c);
  if (pa <= pb && pa <= pc) return a;
  if (pb <= pc) return b;
  return c;
}

function unfilter(raw, width, height, bpp) {
  const stride = width * bpp;
  const out = Buffer.alloc(stride * height);
  let pos = 0;
  for (let y = 0; y < height; y++) {
    const filterType = raw[pos++];
    const row = raw.subarray(pos, pos + stride);
    pos += stride;
    const cur = out.subarray(y * stride, (y + 1) * stride);
    const prev = y > 0 ? out.subarray((y - 1) * stride, y * stride) : null;
    for (let x = 0; x < stride; x++) {
      const v = row[x];
      const a = x >= bpp ? cur[x - bpp] : 0;
      const b = prev ? prev[x] : 0;
      const c = prev && x >= bpp ? prev[x - bpp] : 0;
      let val;
      switch (filterType) {
        case 0: val = v; break;
        case 1: val = v + a; break;
        case 2: val = v + b; break;
        case 3: val = v + ((a + b) >> 1); break;
        case 4: val = v + paeth(a, b, c); break;
        default: throw new Error('未知 PNG filter 类型: ' + filterType);
      }
      cur[x] = val & 0xff;
    }
  }
  return out;
}

/** 把任意 colorType 的像素统一转成 RGBA，便于逐像素比较。 */
function toRGBA(pixels, width, height, colorType) {
  const n = width * height;
  if (colorType === 6) return pixels; // 已是 RGBA
  const out = Buffer.alloc(n * 4);
  for (let i = 0; i < n; i++) {
    if (colorType === 2) {
      out[i * 4] = pixels[i * 3];
      out[i * 4 + 1] = pixels[i * 3 + 1];
      out[i * 4 + 2] = pixels[i * 3 + 2];
      out[i * 4 + 3] = 255;
    } else if (colorType === 0) {
      out[i * 4] = out[i * 4 + 1] = out[i * 4 + 2] = pixels[i];
      out[i * 4 + 3] = 255;
    } else if (colorType === 4) {
      const g = pixels[i * 2];
      out[i * 4] = out[i * 4 + 1] = out[i * 4 + 2] = g;
      out[i * 4 + 3] = pixels[i * 2 + 1];
    }
  }
  return out;
}

// ─── PNG：编码（仅 RGBA / filter 0，够用且最快路径） ──────────────────────

function encodePNG(width, height, rgba) {
  const stride = width * 4;
  const raw = Buffer.alloc((stride + 1) * height);
  for (let y = 0; y < height; y++) {
    raw[y * (stride + 1)] = 0; // filter: None
    rgba.copy(raw, y * (stride + 1) + 1, y * stride, (y + 1) * stride);
  }
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; // bitDepth
  ihdr[9] = 6; // colorType RGBA
  ihdr[10] = 0; // compression
  ihdr[11] = 0; // filter
  ihdr[12] = 0; // interlace
  return Buffer.concat([
    PNG_SIG,
    pngChunk('IHDR', ihdr),
    pngChunk('IDAT', zlib.deflateSync(raw, { level: 9 })),
    pngChunk('IEND', Buffer.alloc(0)),
  ]);
}

// ─── 像素 diff ───────────────────────────────────────────────────────────

/**
 * 逐像素比较两张 RGBA 图。
 * @returns {{mismatchRatio:number,sizeMismatch:boolean,diff:Buffer}}
 *   diff 为 RGBA 缓冲：不一致像素标红，其余黑色（与 hermes 的 diff 图语义一致）。
 */
function diffRGBA(a, b, threshold) {
  const n = a.width * a.height;
  if (a.width !== b.width || a.height !== b.height) {
    // 尺寸不同：整图视为不一致，diff 直接输出 actual 的轮廓（全红更醒目）
    const flat = Buffer.alloc(n * 4);
    for (let i = 0; i < n; i++) {
      flat[i * 4] = flat[i * 4 + 2] = 255;
      flat[i * 4 + 3] = 255;
    }
    return { mismatchRatio: 1, sizeMismatch: true, diff: flat };
  }

  const out = Buffer.alloc(n * 4);
  let mismatched = 0;
  for (let i = 0; i < n; i++) {
    const o = i * 4;
    const different =
      Math.abs(a.data[o] - b.data[o]) > threshold ||
      Math.abs(a.data[o + 1] - b.data[o + 1]) > threshold ||
      Math.abs(a.data[o + 2] - b.data[o + 2]) > threshold ||
      Math.abs(a.data[o + 3] - b.data[o + 3]) > threshold;
    if (different) {
      out[o] = 255;
      out[o + 2] = 255;
      mismatched++;
    }
    out[o + 3] = 255;
  }
  return { mismatchRatio: mismatched / n, sizeMismatch: false, diff: out };
}

// ─── 页面侧辅助：覆盖层检测 / 凭据剥离 ─────────────────────────────────────

/**
 * 等待遮挡视口中心的固定定位覆盖层散去（借 hermes 的 elementFromPoint 思路）。
 *
 * 【为什么不能直接 waitForSelector 可见】
 *   mowen-go 的 #cmConfirm / #testRunModal 等弹层是 position:fixed + inset:0，
 *   此时底层元素在 Playwright 眼里仍「可见」（有 bounding box、非 display:none），
 *   只等可见性会在弹层还盖着时就截图 → 基线永远对不上 / 点到错元素。
 */
async function waitNoOverlay(page, timeoutMs) {
  const deadline = Date.now() + (timeoutMs || OPTIONS.timeoutMs);
  for (;;) {
    const covered = await page
      .evaluate(() => {
        const el = document.elementFromPoint(window.innerWidth / 2, window.innerHeight / 2);
        let node = el;
        while (node) {
          const cs = window.getComputedStyle(node);
          if (cs.position === 'fixed') {
            const r = node.getBoundingClientRect();
            if (
              r.left <= 0 &&
              r.top <= 0 &&
              r.right >= window.innerWidth &&
              r.bottom >= window.innerHeight &&
              r.width > 0 &&
              r.height > 0
            ) {
              return node.id || node.className || 'fixed-overlay';
            }
          }
          node = node.parentElement;
        }
        return null;
      })
      .catch(() => null);

    if (!covered) return true;
    if (Date.now() > deadline) {
      console.warn('[visual] 覆盖层仍未散去: ' + covered + '（超时，继续截图）');
      return false;
    }
    await page.waitForTimeout(200);
  }
}

/** 默认剥离规则：API Key / 凭据键值对 / 本地绝对路径。 */
const DEFAULT_SCRUB_PATTERNS = [
  'sk-[A-Za-z0-9_\\-]{6,}',
  '(?i)(api[_-]?key|apikey|token|secret|password|authorization)\\s*[:=]\\s*["\']?[^\\s"\',}]{4,}',
  '[A-Za-z]:[\\\\/]{1,2}(?:Users|Users|dev|tmp|temp)[\\\\/][^\\s"\'<>]*',
];

/**
 * 截图前把页面里的密钥/本地路径替换成 ***，避免基线图泄露敏感信息。
 * 会往 window.__mowenVisualRestore 挂一个还原函数，截图后调用 restoreSecrets 还原。
 */
async function scrubSecrets(page, patterns) {
  const list = patterns && patterns.length ? patterns : DEFAULT_SCRUB_PATTERNS;
  return page
    .evaluate((pats) => {
      const regexes = pats.map((p) => {
        const ci = p.startsWith('(?i)');
        return new RegExp(ci ? p.slice(4) : p, ci ? 'gi' : 'g');
      });
      const targets = [];
      const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
      while (walker.nextNode()) {
        const node = walker.currentNode;
        if (!node.nodeValue || !node.nodeValue.trim()) continue;
        let val = node.nodeValue;
        let changed = false;
        for (const re of regexes) {
          re.lastIndex = 0;
          if (re.test(val)) {
            val = val.replace(re, '***');
            changed = true;
          }
        }
        if (changed) {
          targets.push({ node, original: node.nodeValue });
          node.nodeValue = val;
        }
      }
      window.__mowenVisualRestore = () => {
        for (const t of targets) t.node.nodeValue = t.original;
        delete window.__mowenVisualRestore;
      };
      return targets.length;
    }, list)
    .catch(() => 0);
}

async function restoreSecrets(page) {
  await page
    .evaluate(() => {
      if (typeof window.__mowenVisualRestore === 'function') window.__mowenVisualRestore();
    })
    .catch(() => {});
}

// ─── 主入口：视觉快照（软告警） ────────────────────────────────────────────

/**
 * 截一张图并与基线比对。**永不抛异常、永不 exit(1)**。
 *
 * @param {import('playwright').Page} page
 * @param {object} opts
 * @param {string} opts.name          快照名（不需要 .png 后缀）
 * @param {number} [opts.width]       视口宽（默认 1280）
 * @param {number} [opts.height]      视口高（默认 800）
 * @param {boolean} [opts.fullPage]   整页截图（默认 false）
 * @param {string} [opts.baselineDir] 基线目录
 * @param {string} [opts.outputDir]   actual/expected/diff 输出目录
 * @param {string[]} [opts.scrubPatterns] 自定义剥离规则
 * @param {boolean} [opts.scrub]      是否剥离（默认 true）
 * @param {boolean} [opts.waitNoOverlay] 是否等覆盖层散去（默认 true）
 * @param {number} [opts.threshold]   单通道容差
 * @param {number} [opts.tolerance]   不一致比例阈值
 * @returns {Promise<{status:'updated'|'no-baseline'|'match'|'diff', name:string,
 *                    baselinePath:string, actualPath:string, expectedPath?:string,
 *                    diffPath?:string, mismatchRatio:number}>}
 */
async function captureVisual(page, opts) {
  const o = Object.assign({}, OPTIONS, opts || {});
  const name = String((opts && opts.name) || 'snapshot').replace(/\.png$/i, '');
  const baselineDir = o.baselineDir;
  const outputDir = o.outputDir;
  ensureDir(baselineDir);
  ensureDir(outputDir);

  const baselinePath = path.join(baselineDir, name + '.png');
  const actualPath = path.join(outputDir, name + '-actual.png');
  const update = process.env.UPDATE_VISUAL === '1';

  const result = {
    status: 'match',
    name,
    baselinePath,
    actualPath,
    mismatchRatio: 0,
  };

  try {
    // 1) 固定视口 —— 尺寸不固定，基线永远对不上
    await page.setViewportSize({ width: o.width, height: o.height });

    // 2) 等覆盖层散去（弹层还盖着时截图是假基线）
    if (o.waitNoOverlay) await waitNoOverlay(page, o.timeoutMs);

    // 3) 等渲染稳定：字体 + 图片 + 两帧 rAF
    await page
      .evaluate(async () => {
        if (document.fonts && document.fonts.ready) {
          try { await document.fonts.ready; } catch (e) { /* 忽略 */ }
        }
        const imgs = Array.from(document.images || []).filter((i) => !i.complete);
        await Promise.all(
          imgs.map((i) => new Promise((res) => { i.onload = i.onerror = res; })),
        );
        await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
      })
      .catch(() => {});
    await page.waitForTimeout(150);

    // 4) 剥离敏感信息后截图
    if (o.scrub) await scrubSecrets(page, o.scrubPatterns);
    const shotBuf = await page.screenshot({
      animations: 'disabled',
      caret: 'hide',
      fullPage: !!o.fullPage,
      timeout: o.timeoutMs,
    });
    if (o.scrub) await restoreSecrets(page);

    fs.writeFileSync(actualPath, shotBuf);

    // 5) 首次运行 / 显式更新 → 直接写基线
    if (update || !fs.existsSync(baselinePath)) {
      fs.writeFileSync(baselinePath, shotBuf);
      result.status = update ? 'updated' : 'no-baseline';
      console.log(
        (update ? '[visual] 已更新基线 ' : '[visual] 尚无基线，已生成 ') + path.relative(ROOT, baselinePath),
      );
      return result;
    }

    // 6) 解码比对
    const actualImg = decodePNG(shotBuf);
    const expectedImg = decodePNG(fs.readFileSync(baselinePath));
    const cmp = diffRGBA(actualImg, expectedImg, o.threshold);
    result.mismatchRatio = cmp.mismatchRatio;

    if (cmp.mismatchRatio <= o.mismatchTolerance) {
      result.status = 'match';
      return result;
    }

    // 7) 有差异 → 落三张图 + 软告警（不 exit）
    result.status = 'diff';
    result.expectedPath = path.join(outputDir, name + '-expected.png');
    result.diffPath = path.join(outputDir, name + '-diff.png');
    fs.writeFileSync(result.expectedPath, fs.readFileSync(baselinePath));
    fs.writeFileSync(result.diffPath, encodePNG(actualImg.width, actualImg.height, cmp.diff));
    console.warn(
      '[visual-diff] ' +
        name +
        ' — ' +
        (cmp.mismatchRatio * 100).toFixed(2) +
        '% 像素不一致' +
        (cmp.sizeMismatch ? '（尺寸不同）' : '') +
        '\n            actual:   ' + path.relative(ROOT, actualPath) +
        '\n            expected: ' + path.relative(ROOT, result.expectedPath) +
        '\n            diff:     ' + path.relative(ROOT, result.diffPath),
    );
    return result;
  } catch (e) {
    // 截图/比对基础设施本身出错也不该让测试挂掉
    result.status = 'error';
    result.error = e && e.message ? e.message : String(e);
    console.warn('[visual] ' + name + ' 视觉比对异常（已忽略）: ' + result.error);
    return result;
  }
}

// ─── B 档：失败才存图 ─────────────────────────────────────────────────────

/**
 * 条件截图：默认**不存图**；仅当 markFailure() 已标记失败、或 FULL_SHOTS=1、
 * 或显式 force 时才落盘到 tmp/shots/。
 *
 * 目的：现有 30 个脚本无条件 page.screenshot 写盘（部分还写进项目根造成污染），
 * 改成按需存图可以省 I/O、避免污染仓库，同时失败时证据一张不少。
 *
 * 【零接入成本】判定依据是**进程退出码**（见 _pendingShots 注释），对所有脚本天然生效：
 *   退出码 != 0 → 落盘；== 0 → 丢弃；FULL_SHOTS=1 → 全量落盘。
 *   markFailure() 只作为附加信号（例如某些脚本失败但仍以 0 退出），不是必需。
 *
 * @param {import('playwright').Page|import('playwright').Locator} target
 *        页面或元素定位器（两者都有 .screenshot）
 * @param {string} name 文件名（不需要 .png）
 * @param {object} [opts] force/always 立即落盘；fullPage；dir；screenshotOptions
 * @returns {Promise<string|null>} force/always 时返回落盘路径；否则返回 null
 *         （图在内存里待定，退出时按退出码决定是否写盘）
 */
async function shot(target, name, opts) {
  const o = opts || {};
  if (!target || typeof target.screenshot !== 'function') return null;

  const file = String(name || 'shot').replace(/\.png$/i, '') + '.png';
  const outDir = o.dir || OPTIONS.shotsDir;
  const outPath = path.join(outDir, file);

  try {
    const so = Object.assign({ timeout: o.timeout || OPTIONS.timeoutMs }, o.screenshotOptions || {});
    if (o.fullPage !== undefined) so.fullPage = o.fullPage;
    // 关键：**总是**截图，但只进内存缓冲，不落盘。
    const buf = await target.screenshot(so);

    // 强制存图：显式 force/always，或 FULL_SHOTS=1（截图工具类脚本走这条）
    const force = o.force === true || o.always === true || process.env.FULL_SHOTS === '1';
    if (force) {
      ensureDir(outDir);
      fs.writeFileSync(outPath, buf);
      return outPath;
    }

    // 否则挂到待定队列，由退出钩子按退出码决定生死
    installExitHook();
    _pendingShots.push({ name: file, outPath, buffer: buf });
    return null; // 尚未落盘
  } catch (e) {
    console.warn('[shot] 截图失败 ' + file + ': ' + ((e && e.message) || e));
    return null;
  }
}

/**
 * 显式落盘所有待定截图（正常退出且无失败时会自动丢弃）。
 * @returns {string[]} 已落盘的路径
 */
function flushShots() {
  const written = [];
  for (const item of _pendingShots) {
    try {
      ensureDir(path.dirname(item.outPath));
      fs.writeFileSync(item.outPath, item.buffer);
      written.push(item.outPath);
    } catch (e) {
      /* 忽略 */
    }
  }
  _pendingShots.length = 0;
  return written;
}

module.exports = {
  // 配置
  setVisualOptions,
  getVisualOptions,
  markFailure,
  resetFailure,
  // 视觉快照
  captureVisual,
  waitNoOverlay,
  scrubSecrets,
  restoreSecrets,
  // 条件截图（默认按退出码决定落盘；force/always/FULL_SHOTS 立即落盘）
  shot,
  flushShots,
  // PNG 工具（可单独用于自测）
  decodePNG,
  encodePNG,
  diffRGBA,
  crc32,
  // 常量
  DEFAULTS,
  ROOT,
};
