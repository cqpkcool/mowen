# -*- coding: utf-8 -*-
"""生成能力自检（测试界面）使用的 demo 测试数据目录 test_dir/。

约定（与前端 app.js heuristicDefault 一致）：
  输入文件  test_dir/input<序号>.<扩展名>
  输出文件  test_dir/<工具名>/out.<扩展名>

写入位置（工具执行的相对路径解析基准）：
  1. <root>/workspace/test_dir                 全局工作区（未带 workerId 时）
  2. <root>/.mowen/workspace/<worker>/test_dir 各 worker 工作目录（带 workerId 时）
  两者都在 .gitignore 内（workspace/、.mowen/），不会入库。

用法：
  python scripts/gen_test_dir.py [--root 目录] [--force]

生成内容：
  input.jpg / input1.jpg / input2.jpg / input.png  图片（ffmpeg，缺失时退化为最小 JPEG）
  input.mp4                                        3 秒测试视频（含 440Hz 音轨）
  input.pdf / input1.pdf / input2.pdf              中文 2 页 PDF（无头 Chrome 打印；失败退化英文手写版）
  input.docx                                       最小 docx（zip）
  input.txt / test.txt                             文本 "Hello, World!"
  demo_dir/                                        create_dirs 演示目录
  <各工具名>/                                      输出目录（image_* / video_* / pdf_* 等）
"""
import argparse
import os
import shutil
import subprocess
import sys
import zipfile

TXT = "Hello, World!\n"

# 需要预建的输出目录（与工具名一一对应，media 单文件输出不会自动建父目录）
OUT_DIRS = [
    "image_compress", "image_convert", "image_resize", "image_stitch",
    "image_compress_batch", "image_resize_batch", "image_convert_batch",
    "video_compress", "video_extract_audio", "video_extract_frames",
    "video_to_gif", "video_cut",
    "pdf_merge", "pdf_compress", "pdf_extract_pages", "pdf_rotate", "pdf_images_to_pdf",
]

# 1x1 灰色 JPEG（ffmpeg 不可用时的兜底，保证文件是合法 JPEG）
MINI_JPEG = bytes([
    0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0x4A, 0x46, 0x49, 0x46, 0x00, 0x01,
    0x01, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0xFF, 0xDB, 0x00, 0x43,
    0x00, 0x08, 0x06, 0x06, 0x07, 0x06, 0x05, 0x08, 0x07, 0x07, 0x07, 0x09,
    0x09, 0x08, 0x0A, 0x0C, 0x14, 0x0D, 0x0C, 0x0B, 0x0B, 0x0C, 0x19, 0x12,
    0x13, 0x0F, 0x14, 0x1D, 0x1A, 0x1F, 0x1E, 0x1D, 0x1A, 0x1C, 0x1C, 0x20,
    0x24, 0x2E, 0x27, 0x20, 0x22, 0x2C, 0x23, 0x1C, 0x1C, 0x28, 0x37, 0x29,
    0x2C, 0x30, 0x31, 0x34, 0x34, 0x34, 0x1F, 0x27, 0x39, 0x3D, 0x38, 0x32,
    0x3C, 0x2E, 0x33, 0x34, 0x32, 0xFF, 0xC0, 0x00, 0x0B, 0x08, 0x00, 0x01,
    0x00, 0x01, 0x01, 0x01, 0x11, 0x00, 0xFF, 0xC4, 0x00, 0x1F, 0x00, 0x00,
    0x01, 0x05, 0x01, 0x01, 0x01, 0x01, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08,
    0x09, 0x0A, 0x0B, 0xFF, 0xC4, 0x00, 0xB5, 0x10, 0x00, 0x02, 0x01, 0x03,
    0x03, 0x02, 0x04, 0x03, 0x05, 0x05, 0x04, 0x04, 0x00, 0x00, 0x01, 0x7D,
    0x01, 0x02, 0x03, 0x00, 0x04, 0x11, 0x05, 0x12, 0x21, 0x31, 0x41, 0x06,
    0x13, 0x51, 0x61, 0x07, 0x22, 0x71, 0x14, 0x32, 0x81, 0x91, 0xA1, 0x08,
    0x23, 0x42, 0xB1, 0xC1, 0x15, 0x52, 0xD1, 0xF0, 0x24, 0x33, 0x62, 0x72,
    0x82, 0x09, 0x0A, 0x16, 0x17, 0x18, 0x19, 0x1A, 0x25, 0x26, 0x27, 0x28,
    0x29, 0x2A, 0x34, 0x35, 0x36, 0x37, 0x38, 0x39, 0x3A, 0x43, 0x44, 0x45,
    0x46, 0x47, 0x48, 0x49, 0x4A, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58, 0x59,
    0x5A, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68, 0x69, 0x6A, 0x73, 0x74, 0x75,
    0x76, 0x77, 0x78, 0x79, 0x7A, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0x89,
    0x8A, 0x92, 0x93, 0x94, 0x95, 0x96, 0x97, 0x98, 0x99, 0x9A, 0xA2, 0xA3,
    0xA4, 0xA5, 0xA6, 0xA7, 0xA8, 0xA9, 0xAA, 0xB2, 0xB3, 0xB4, 0xB5, 0xB6,
    0xB7, 0xB8, 0xB9, 0xBA, 0xC2, 0xC3, 0xC4, 0xC5, 0xC6, 0xC7, 0xC8, 0xC9,
    0xCA, 0xD2, 0xD3, 0xD4, 0xD5, 0xD6, 0xD7, 0xD8, 0xD9, 0xDA, 0xE1, 0xE2,
    0xE3, 0xE4, 0xE5, 0xE6, 0xE7, 0xE8, 0xE9, 0xEA, 0xF1, 0xF2, 0xF3, 0xF4,
    0xF5, 0xF6, 0xF7, 0xF8, 0xF9, 0xFA, 0xFF, 0xDA, 0x00, 0x08, 0x01, 0x01,
    0x00, 0x00, 0x3F, 0x00, 0x37, 0xFF, 0xD9,
])


def find_ffmpeg():
    env = os.environ.get("FFMPEG")
    if env and os.path.isfile(env):
        return env
    return shutil.which("ffmpeg")


def ffmpeg_run(ff, args):
    r = subprocess.run([ff, "-y", "-loglevel", "error"] + args,
                       stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    if r.returncode != 0:
        raise RuntimeError(r.stderr.decode("utf-8", "replace").strip() or "ffmpeg 失败")


def gen_images(d, ff):
    """生成图片测试数据。"""
    if not ff:
        for n in ("input.jpg", "input1.jpg", "input2.jpg"):
            open(os.path.join(d, n), "wb").write(MINI_JPEG)
        print("  ! ffmpeg 未找到，input*.jpg 退化为 1x1 JPEG；input.png / input.mp4 跳过")
        return
    # 640x480 彩色渐变（同一张图复制三份，方便批量拼接/压缩/转换）
    ffmpeg_run(ff, ["-f", "lavfi", "-i", "testsrc=size=640x480:rate=1:duration=1",
                    "-frames:v", "1", os.path.join(d, "input.jpg")])
    for n in ("input1.jpg", "input2.jpg"):
        shutil.copyfile(os.path.join(d, "input.jpg"), os.path.join(d, n))
    ffmpeg_run(ff, ["-f", "lavfi", "-i", "testsrc=size=640x480:rate=1:duration=1",
                    "-frames:v", "1", os.path.join(d, "input.png")])


def gen_video(d, ff):
    """生成 3 秒测试视频（含 440Hz 音轨，供 video_extract_audio 使用）。"""
    if not ff:
        return
    ffmpeg_run(ff, [
        "-f", "lavfi", "-i", "testsrc=size=640x480:rate=25:duration=3",
        "-f", "lavfi", "-i", "sine=frequency=440:duration=3",
        "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest",
        os.path.join(d, "input.mp4"),
    ])


def find_chrome():
    env = os.environ.get("CHROME")
    if env and os.path.isfile(env):
        return env
    for p in (r"C:\Program Files\Google\Chrome\Application\chrome.exe",
              r"C:\Program Files (x86)\Google\Chrome\Application\chrome.exe",
              os.path.expandvars(r"%LOCALAPPDATA%\Google\Chrome\Application\chrome.exe")):
        if os.path.isfile(p):
            return p
    return shutil.which("chrome") or shutil.which("msedge")


CH_PDF_HTML = """<!DOCTYPE html>
<html><head><meta charset="utf-8"><style>
body { font-family: "Microsoft YaHei", "SimSun", sans-serif; font-size: 14pt; margin: 48pt; }
h1 { font-size: 20pt; }
.br { page-break-after: always; }
</style></head><body>
<div class="br">
<h1>中文 PDF 测试文档（第 1 页）</h1>
<p>你好，世界！这是一份用于能力自检的中文测试 PDF。</p>
<p>萌窝（mowen）是一个 AI Agent 可视化编辑器，支持 agent loop 画布与 function calling 工具测试。</p>
<p>本页包含常用汉字、全角标点与英文混排：Hello, World! 2026-09-09。</p>
</div>
<h1>中文 PDF 测试文档（第 2 页）</h1>
<p>第二页用于验证逐页提取：页码分隔、max_pages 截断等场景。</p>
<p>春眠不觉晓，处处闻啼鸟。夜来风雨声，花落知多少。</p>
<p>床前明月光，疑是地上霜。举头望明月，低头思故乡。</p>
</body></html>"""


def gen_pdf_chrome(d, chrome):
    """用无头 Chrome 打印 HTML 生成含中文的 PDF（字体内嵌 + ToUnicode，提取库可正确解码）。"""
    html = os.path.join(d, "_gen_pdf.html")
    out = os.path.join(d, "input.pdf")
    with open(html, "w", encoding="utf-8") as f:
        f.write(CH_PDF_HTML)
    r = subprocess.run([chrome, "--headless=new", "--disable-gpu", "--no-sandbox",
                        "--no-pdf-header-footer",
                        "--print-to-pdf=" + out, "file:///" + html.replace("\\", "/")],
                       stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=60)
    os.remove(html)
    if r.returncode != 0 or not os.path.isfile(out) or os.path.getsize(out) < 500:
        raise RuntimeError(r.stderr.decode("utf-8", "replace").strip() or "Chrome 打印 PDF 失败")


def build_pdf(pages):
    """手写最小合法 PDF（多页，页面含一行文字）。"""
    objs = []           # 1-based 对象体
    n_pages = len(pages)
    kids = " ".join("%d 0 R" % (3 + i) for i in range(n_pages))
    objs.append(b"<< /Type /Catalog /Pages 2 0 R >>")
    objs.append(("<< /Type /Pages /Kids [%s] /Count %d >>" % (kids, n_pages)).encode("utf-8"))
    font_id = 3 + n_pages
    for i, txt in enumerate(pages):
        objs.append(("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] "
                     "/Resources << /Font << /F1 %d 0 R >> >> /Contents %d 0 R >>"
                     % (font_id, font_id + 1 + i)).encode("utf-8"))
    objs.append(b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
    for txt in pages:
        body = ("BT /F1 24 Tf 72 760 Td (%s) Tj ET" % txt).encode("latin-1", "replace")
        objs.append(b"<< /Length %d >>\nstream\n" % len(body) + body + b"\nendstream")

    out = bytearray(b"%PDF-1.4\n")
    offsets = []
    for i, body in enumerate(objs, start=1):
        offsets.append(len(out))
        out += ("%d 0 obj\n" % i).encode("ascii") + body + b"\nendobj\n"
    xref_pos = len(out)
    out += ("xref\n0 %d\n" % (len(objs) + 1)).encode("ascii")
    out += b"0000000000 65535 f \n"
    for off in offsets:
        out += ("%010d 00000 n \n" % off).encode("ascii")
    out += ("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n"
            % (len(objs) + 1, xref_pos)).encode("ascii")
    return bytes(out)


def gen_docs(d):
    # PDF：中文内容用无头 Chrome 打印（Helvetica 手写版中文会乱码/无法提取），
    # 失败时退化为英文手写版。另复制两份供 pdf_merge 使用。
    chrome = find_chrome()
    try:
        if chrome:
            gen_pdf_chrome(d, chrome)
        else:
            raise RuntimeError("未找到 Chrome/Edge")
    except Exception as e:
        print("  ! Chrome 生成中文 PDF 失败（%s），退化为英文手写 PDF" % e)
        pdf = build_pdf(["MOWEN TEST PDF - PAGE 1", "MOWEN TEST PDF - PAGE 2"])
        open(os.path.join(d, "input.pdf"), "wb").write(pdf)
    for n in ("input1.pdf", "input2.pdf"):
        shutil.copyfile(os.path.join(d, "input.pdf"), os.path.join(d, n))

    # 最小 docx
    ct = ('<?xml version="1.0" encoding="UTF-8" standalone="yes"?>'
          '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">'
          '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>'
          '<Default Extension="xml" ContentType="application/xml"/>'
          '<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>'
          '</Types>')
    rels = ('<?xml version="1.0" encoding="UTF-8" standalone="yes"?>'
            '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">'
            '<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>'
            '</Relationships>')
    doc = ('<?xml version="1.0" encoding="UTF-8" standalone="yes"?>'
           '<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">'
           '<w:body><w:p><w:r><w:t>Hello, World!</w:t></w:r></w:p>'
           '<w:p><w:r><w:t>MOWEN TEST DOCX</w:t></w:r></w:p></w:body></w:document>')
    with zipfile.ZipFile(os.path.join(d, "input.docx"), "w", zipfile.ZIP_DEFLATED) as z:
        z.writestr("[Content_Types].xml", ct)
        z.writestr("_rels/.rels", rels)
        z.writestr("word/document.xml", doc)


def target_dirs(root):
    """工具执行时相对路径的解析基准目录（全局工作区 + 各 worker 工作目录）。"""
    out = [os.path.join(root, "workspace", "test_dir")]
    ws = os.path.join(root, ".mowen", "workspace")
    if os.path.isdir(ws):
        for name in sorted(os.listdir(ws)):
            p = os.path.join(ws, name)
            if os.path.isdir(p):
                out.append(os.path.join(p, "test_dir"))
    return out


def build(d, ff):
    if os.path.isdir(d):
        shutil.rmtree(d)
    os.makedirs(d, exist_ok=True)
    gen_images(d, ff)
    gen_video(d, ff)
    gen_docs(d)
    for n in ("input.txt", "test.txt"):
        open(os.path.join(d, n), "w", encoding="utf-8", newline="\n").write(TXT)
    os.makedirs(os.path.join(d, "demo_dir"), exist_ok=True)
    for name in OUT_DIRS:
        os.makedirs(os.path.join(d, name), exist_ok=True)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--root", default=os.path.dirname(os.path.dirname(os.path.abspath(__file__))),
                    help="项目根目录（默认脚本上一级）")
    ap.add_argument("--force", action="store_true", help="已存在 test_dir 时先清空再生成")
    ap.add_argument("--dir", action="append", default=None,
                    help="额外指定写入目录（可多次），默认自动发现 workspace 与各 worker 目录")
    a = ap.parse_args()

    ff = find_ffmpeg()
    print("ffmpeg = " + (ff or "(不可用，图片/视频退化为最小文件)"))

    if a.dir:
        dirs = [os.path.join(x, "test_dir") if os.path.basename(x) != "test_dir" else x
                for x in a.dir]
    else:
        dirs = target_dirs(a.root)
        # 历史版本可能生成在仓库根 test_dir，清理掉避免误导
        legacy = os.path.join(a.root, "test_dir")
        if os.path.isdir(legacy) and a.force:
            shutil.rmtree(legacy)

    if not a.force and any(os.path.isdir(d) for d in dirs):
        print("提示：已存在 test_dir，加 --force 覆盖重建")

    for d in dirs:
        if os.path.isdir(d) and not a.force:
            print("跳过（已存在）：" + d)
            continue
        os.makedirs(os.path.dirname(d), exist_ok=True)
        build(d, ff)
        print("已生成 " + d)

    if dirs:
        d = dirs[0]
        print("首个目录内容：")
        for n in sorted(os.listdir(d)):
            p = os.path.join(d, n)
            tag = "<dir>" if os.path.isdir(p) else "%8d B" % os.path.getsize(p)
            print("  %-24s %s" % (n, tag))
    return 0


if __name__ == "__main__":
    sys.exit(main())
