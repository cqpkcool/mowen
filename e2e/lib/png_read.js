// 产品产物字节的**独立**读侧：PNG 像素 + PSD 文件头。
//
// 为什么要有这一份，而不是直接信 psd_read / image_info 的回执：
//   那两条走的是产品自己的解码链（internal/imgproc）。拿它当尺子量它自己写下的文件，
//   等于「写侧与读侧共享同一个错」——编码把 RGBA 写成 BGRA、把行宽算错半格，只要解码器同样错，
//   回执一路绿，而磁盘上那张图在 Photoshop 里是花的。
//   下面只用 Node 自带的 zlib + 手写块解析，与被测实现零共享代码。
//
// 覆盖范围（按本族写侧实际产出的形状；超出的一律**抛错**而不是猜——
// 读不懂就红，比读出一个看着合理的错值有用得多）：
//   PNG：非交错（Adam7 抛错，写侧不产它）、位深 1/2/4/8/16、colorType 0/2/3/4/6、tRNS。
//   PSD：仅 26 字节文件头。图层树要变长解析 Layer Records，超出本套件的需要，
//        图层内容改由 psd_layer_export 导出的那张 PNG 核对（写侧→文件→产品读侧→PNG→本文件），
//        链条里唯一同源的环节只有产品读侧一格。
const zlib = require('zlib');
const fs = require('fs');

// PNG_SIG 八字节签名 `\x89PNG\r\n\x1a\n`。
// ⚠️ 末字节是 0x0A（LF）不是 0x0D：这四字节 \r\n\x1a\n 的用途是让传输层认出「换行被改写过」，
// 抄成 0D 结尾会把产品写下的合法 PNG 全判成坏文件（本文件第一版就栽在这里，实测签名为
// 89 50 4e 47 0d 0a 1a 0a）。
const PNG_SIG = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

// CHANNELS colorType → 每像素通道数。取值域就这五个，出现别的都是坏文件。
const CHANNELS = { 0: 1, 2: 3, 3: 1, 4: 2, 6: 4 };

// COLOR_TYPE_NAME 给人看的 colorType 名字（断言详情里要说清是哪张图的哪种像素布局）。
const COLOR_TYPE_NAME = { 0: 'gray', 2: 'rgb', 3: 'palette', 4: 'gray+alpha', 6: 'rgba' };

// readBit 从去滤波后的行缓冲里取第 chIdx 个**通道采样**的原始值。
// 通道是逐像素紧密排列的（不是先排完所有 R 再排 G），所以位偏移 = chIdx * depth。
// depth 1/2/4 时一个字节塞多格，规范规定 MSB-first（最高位在左）。
function readBit(buf, stride, y, chIdx, depth) {
  const bit = chIdx * depth;
  const off = y * stride + Math.floor(bit / 8);
  if (depth === 8) return buf[off];
  if (depth === 16) return (buf[off] << 8) | buf[off + 1];
  const shift = 8 - depth - (bit % 8);
  return (buf[off] >> shift) & ((1 << depth) - 1);
}

// scaleTo8 把任意位深的采样折到 0..255 刻度。
// 16 位取高字节（对按 255 倍数铺的夹具是精确的）；1/2/4 位按满量程放大，
// 所以 1 位的「1」是 255 而不是 8 —— 这一档按 (1<<depth)-1 归一，不是按 255 右移。
function scaleTo8(v, depth) {
  if (depth === 8) return v;
  if (depth === 16) return (v >> 8) & 0xff;
  return Math.round(v * 255 / ((1 << depth) - 1));
}

// paeth 滤波的预测子（PNG 规范 6.3：取 a/b/c 里离 a+b-c 最近的那个）。
function paeth(a, b, c) {
  const p = a + b - c;
  const pa = Math.abs(p - a), pb = Math.abs(p - b), pc = Math.abs(p - c);
  if (pa <= pb && pa <= pc) return a;
  if (pb <= pc) return b;
  return c;
}

// decodePng 解一张非交错 PNG。
//
// 契约：输入完整文件字节，返回 { width, height, depth, colorType, colorTypeName, channels, rows, at }。
// rows 是 [[{r,g,b,a}]]（逐行逐列），at(x,y) 回同一枚对象。
// 灰度族的 g/b 复制 r；没有 alpha 通道时 a=255；调色板按 PLTE(+tRNS) 展开。
function decodePng(buf) {
  if (!Buffer.isBuffer(buf)) buf = Buffer.from(buf);
  if (buf.length < 8 || buf.compare(PNG_SIG, 0, 8, 0, 8) !== 0) {
    throw new Error('不是 PNG：前 8 字节不等于签名');
  }
  let p = 8;
  let ihdr = null, plte = null, trns = null;
  const idat = [];
  const seen = [];
  while (p + 12 <= buf.length) {
    const len = buf.readUInt32BE(p);
    const type = buf.toString('ascii', p + 4, p + 8);
    const data = buf.subarray(p + 8, p + 8 + len);
    seen.push(type);
    if (type === 'IHDR') {
      ihdr = {
        width: data.readUInt32BE(0),
        height: data.readUInt32BE(4),
        depth: data[8],
        color: data[9],
        filter: data[10],
        interlace: data[12]
      };
    } else if (type === 'PLTE') {
      plte = Buffer.from(data);
    } else if (type === 'tRNS') {
      trns = Buffer.from(data);
    } else if (type === 'IDAT') {
      idat.push(Buffer.from(data));
    } else if (type === 'IEND') {
      break;
    }
    p += 12 + len;
  }
  if (!ihdr) throw new Error('PNG 缺 IHDR，读到的块序列：' + seen.join(','));
  if (ihdr.interlace !== 0) throw new Error('不支持交错 PNG（interlace=' + ihdr.interlace + '）：写侧不产这种');
  if (ihdr.filter !== 0) throw new Error('不支持非自适应滤波（filter=' + ihdr.filter + '）');
  const ch = CHANNELS[ihdr.color];
  if (!ch) throw new Error('未知 colorType=' + ihdr.color);
  if ([1, 2, 4, 8, 16].indexOf(ihdr.depth) < 0) throw new Error('未知位深=' + ihdr.depth);
  if (ihdr.color === 3 && !plte) throw new Error('调色板 PNG 没有 PLTE 块');

  const raw = zlib.inflateSync(Buffer.concat(idat));
  const bppBits = ch * ihdr.depth;
  const stride = Math.ceil(ihdr.width * bppBits / 8);
  // 每行前面多一字节滤波类型，所以像素流总长恒为 height*(stride+1)。
  // 这条校验是整套件的承重闸：行宽算错半格时，后面每个像素的坐标都会悄悄偏移。
  if (raw.length !== ihdr.height * (stride + 1)) {
    throw new Error('像素流长度对不上：期望 ' + ihdr.height * (stride + 1) + '，得 ' + raw.length);
  }
  const out = Buffer.alloc(ihdr.height * stride);
  // bpp 是**滤波**用的「每像素字节数」，规范规定不足 1 字节按 1 算（1/2/4 位图那档）。
  const bpp = Math.max(1, Math.ceil(bppBits / 8));
  for (let y = 0; y < ihdr.height; y++) {
    const ft = raw[y * (stride + 1)];
    const rowStart = y * (stride + 1) + 1;
    for (let x = 0; x < stride; x++) {
      const cur = raw[rowStart + x];
      const a = x >= bpp ? out[y * stride + x - bpp] : 0;
      const b = y > 0 ? out[(y - 1) * stride + x] : 0;
      const c = (x >= bpp && y > 0) ? out[(y - 1) * stride + x - bpp] : 0;
      let v;
      switch (ft) {
        case 0: v = cur; break;
        case 1: v = cur + a; break;
        case 2: v = cur + b; break;
        case 3: v = cur + ((a + b) >> 1); break;
        case 4: v = cur + paeth(a, b, c); break;
        default: throw new Error('未知滤波类型=' + ft + '（第 ' + y + ' 行）');
      }
      out[y * stride + x] = v & 0xff;
    }
  }

  const at = (x, y) => {
    if (x < 0 || y < 0 || x >= ihdr.width || y >= ihdr.height) {
      throw new Error('取样越界：(' + x + ',' + y + ') 不在 ' + ihdr.width + 'x' + ihdr.height + ' 里');
    }
    // g(k)：这一格第 k 个通道，折到 8 位刻度。
    const g = (k) => scaleTo8(readBit(out, stride, y, x * ch + k, ihdr.depth), ihdr.depth);
    let r, gg, bb, a;
    switch (ihdr.color) {
      case 0: {
        r = gg = bb = g(0);
        // 灰度 PNG 的透明由 tRNS 点名「某一个灰值」，不是逐格 alpha。
        const key = (trns && trns.length >= 2) ? ((trns[0] << 8) | trns[1]) : -1;
        a = (key >= 0 && readBit(out, stride, y, x * ch, ihdr.depth) === key) ? 0 : 255;
        break;
      }
      case 4: r = gg = bb = g(0); a = g(1); break;
      case 2: r = g(0); gg = g(1); bb = g(2); a = 255; break;
      case 6: r = g(0); gg = g(1); bb = g(2); a = g(3); break;
      default: {
        const idx = readBit(out, stride, y, x, ihdr.depth);
        if (idx * 3 + 2 >= plte.length) throw new Error('调色板索引越界：' + idx);
        r = plte[idx * 3]; gg = plte[idx * 3 + 1]; bb = plte[idx * 3 + 2];
        a = (trns && idx < trns.length) ? trns[idx] : 255;
      }
    }
    return { r, g: gg, b: bb, a };
  };
  const rows = [];
  for (let y = 0; y < ihdr.height; y++) {
    const line = [];
    for (let x = 0; x < ihdr.width; x++) line.push(at(x, y));
    rows.push(line);
  }
  return {
    width: ihdr.width, height: ihdr.height, depth: ihdr.depth,
    colorType: ihdr.color, colorTypeName: COLOR_TYPE_NAME[ihdr.color],
    channels: ch, rows, at
  };
}

// readPsdHeader 只读 PSD/PSB 的 26 字节定长头。
//
// 字段偏移（这是本文件第一版抄错过的地方，逐条写死）：
//   0  signature '8BPS'(4) · 4  version(2) · 6  **reserved(6 字节，不是 4)** ·
//   12 channels(2) · 14 height(4) · 18 width(4) · 22 depth(**2 字节**）· 24 colorMode(2)。
// ⚠️ 两条最容易错的：保留字段是 6 字节（把它的宽度记成 4，后面每个数都会偏 2 格，
//   读出来是「channels=0、height=196608」这种一看就不存在的形状——实测就是这样露出来的）；
//   尺寸是**高在前、宽在后**，与 PNG 相反。位深只有 2 字节，按 4 字节读会把后面的色彩模式一起吃进来
//   （实测读出 524291 = 0x00080003，正暴露了这一点）。
function readPsdHeader(buf) {
  if (!Buffer.isBuffer(buf)) buf = Buffer.from(buf);
  if (buf.length < 26) throw new Error('PSD 不足 26 字节头部，得 ' + buf.length);
  const sig = buf.toString('ascii', 0, 4);
  if (sig !== '8BPS') throw new Error('不是 PSD/PSB：签名读到 ' + JSON.stringify(sig));
  const version = buf.readUInt16BE(4);
  if (version !== 1 && version !== 2) throw new Error('未知 PSD 版本=' + version);
  // 保留的 6 字节恒为 0：读到非 0 说明前面的偏移已经跑偏，后面的数全部不可信。
  for (let i = 6; i < 12; i++) {
    if (buf[i] !== 0) throw new Error('PSD 头保留字段第 ' + i + ' 字节应为 0，读到 ' + buf[i] + '（偏移跑偏）');
  }
  return {
    signature: sig,
    version,
    format: version === 1 ? 'psd' : 'psb',
    channels: buf.readUInt16BE(12),
    height: buf.readUInt32BE(14),
    width: buf.readUInt32BE(18),
    depth: buf.readUInt16BE(22),
    mode: buf.readUInt16BE(24)
  };
}

// readPsdHeaderFile 从磁盘读头部（文件不存在如实抛错，不返回 undefined：
// 断言侧要靠前置闸门把「没落盘」和「落了一张坏文件」分开报）。
function readPsdHeaderFile(file) {
  if (!fs.existsSync(file)) throw new Error('文件不存在：' + file);
  return readPsdHeader(fs.readFileSync(file));
}

// readPngFile 从磁盘读一张 PNG 并解出像素。
function readPngFile(file) {
  if (!fs.existsSync(file)) throw new Error('文件不存在：' + file);
  return decodePng(fs.readFileSync(file));
}

module.exports = { decodePng, readPngFile, readPsdHeader, readPsdHeaderFile };
