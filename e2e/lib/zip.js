// e2e 夹具公共件：在内存里打包一份最小 Zip（不依赖任何第三方 zip 库）。
//
// 为什么单独立一份而不是让每种 Office 夹具各写一遍：
//   docx / xlsx / pptx 三份夹具的打包那一段是**同一段代码**（CRC32 表、本地头、中央目录、EOCD），
//   而它们的坏法是一样的——Zip 头里任一字段抄错，读侧的报错都是「这不是个包」，
//   三种格式各自去猜自己那半到底哪去了，判据就分叉成三份。抽出来只留一处，
//   三份夹具的断言才能都假定「包是合法的，红点只在内容上」。
//
// 只放 OOXML 读侧真正要的东西：deflateRaw 压缩 + 手写中央目录（Zip 规范 APPNOTE 6.3）。
// 不做加密、不做分卷、不写额外字段——夹具越薄，红点越只能是内容造成的。

const zlib = require('zlib');

// ── CRC32（Zip 规范要求，表驱动）──
const CRC_TABLE = (() => {
  const t = new Int32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c;
  }
  return t;
})();

function crc32(buf) {
  let c = -1;
  for (let i = 0; i < buf.length; i++) c = CRC_TABLE[(c ^ buf[i]) & 0xff] ^ (c >>> 8);
  return (c ^ -1) >>> 0;
}

// ── 一条流：本地头 + 数据 ──
function localEntry(name, raw) {
  const nameBuf = Buffer.from(name, 'utf8');
  const comp = zlib.deflateRawSync(raw, { level: 9 });
  const crc = crc32(raw);
  const lh = Buffer.alloc(30);
  lh.writeUInt32LE(0x04034b50, 0);
  lh.writeUInt16LE(20, 4);      // version needed
  lh.writeUInt16LE(0, 6);       // flags
  lh.writeUInt16LE(8, 8);       // method: deflate
  lh.writeUInt16LE(0, 10);      // mod time
  lh.writeUInt16LE(0x2100, 12); // mod date（固定一个合法日期，Zip 除全 0 之外无要求）
  lh.writeUInt32LE(crc, 14);
  lh.writeUInt32LE(comp.length, 18);
  lh.writeUInt32LE(raw.length, 22);
  lh.writeUInt16LE(nameBuf.length, 26);
  lh.writeUInt16LE(0, 28);      // extra len
  return {
    local: Buffer.concat([lh, nameBuf, comp]),
    nameBuf, crc, compLen: comp.length, rawLen: raw.length,
  };
}

/**
 * 打包一份 Zip。
 *
 * @param {[string, string|Buffer][]} files 逐条 [路径, 内容]；路径用正斜杠（OOXML 要求）
 * @returns {Buffer}
 */
function packZip(files) {
  const parts = [];
  const central = [];
  let offset = 0;
  for (const [name, text] of files) {
    const raw = Buffer.isBuffer(text) ? text : Buffer.from(String(text), 'utf8');
    const e = localEntry(name, raw);
    parts.push(e.local);
    const cd = Buffer.alloc(46);
    cd.writeUInt32LE(0x02014b50, 0);
    cd.writeUInt16LE(20, 4);    // version made by
    cd.writeUInt16LE(20, 6);    // version needed
    cd.writeUInt16LE(0, 8);     // flags
    cd.writeUInt16LE(8, 10);    // method
    cd.writeUInt16LE(0, 12);    // time
    cd.writeUInt16LE(0x2100, 14);
    cd.writeUInt32LE(e.crc, 16);
    cd.writeUInt32LE(e.compLen, 20);
    cd.writeUInt32LE(e.rawLen, 24);
    cd.writeUInt16LE(e.nameBuf.length, 28);
    cd.writeUInt16LE(0, 30);    // extra
    cd.writeUInt16LE(0, 32);    // comment
    cd.writeUInt16LE(0, 34);    // disk start
    cd.writeUInt16LE(0, 36);    // internal attrs
    cd.writeUInt32LE(0, 38);    // external attrs
    cd.writeUInt32LE(offset, 42);
    central.push(Buffer.concat([cd, e.nameBuf]));
    offset += e.local.length;
  }
  const cdBuf = Buffer.concat(central);
  const eocd = Buffer.alloc(22);
  eocd.writeUInt32LE(0x06054b50, 0);
  eocd.writeUInt16LE(0, 4);
  eocd.writeUInt16LE(0, 6);
  eocd.writeUInt16LE(central.length, 8);
  eocd.writeUInt16LE(central.length, 10);
  eocd.writeUInt32LE(cdBuf.length, 12);
  eocd.writeUInt32LE(offset, 16);
  eocd.writeUInt16LE(0, 20);
  return Buffer.concat([Buffer.concat(parts), cdBuf, eocd]);
}

// ── XML 转义（夹具里的文字是断言判据，被当成 XML 吃掉的话断言就悬在空串上了）──
const xmlText = (s) => String(s == null ? '' : s)
  .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
const xmlAttr = (s) => xmlText(s).replace(/"/g, '&quot;');

module.exports = { packZip, crc32, xmlText, xmlAttr };
