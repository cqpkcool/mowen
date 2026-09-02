#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""mowen browser_exec harness —— 自包含 Playwright 浏览器驱动。

替代 browser-use / browser-harness：从 stdin 读取 Python 代码，预导入一组
浏览器助手（helpers），用 Playwright 同步 API 驱动位于
PLAYWRIGHT_BROWSERS_PATH 下的本地 Chromium。每次调用拉起一个全新浏览器，
退出时关闭，避免守护进程/pid 相关的 Windows 回收站 safe-delete 崩溃。

协议（与历史 browser-use CLI 模式对齐，便于模型复用）：
  - 代码经 stdin 逐字传入；用 print() 取回数据。
  - 助手：goto_url / wait_for_load / page_info / js / fill_input /
          click_at_xy / capture_screenshot / new_tab / cdp / ensure_real_tab
  - capture_screenshot() 把截图路径 print 到 stdout，供 Java 侧抓取。
  - 退出码 0 成功；异常时打印 traceback 且退出码 1。
"""
import os
import sys
import json
import traceback
import time

# 工作区：优先 MOWEN_BROWSER_WORKSPACE / BH_AGENT_WORKSPACE，否则当前目录。
WORKSPACE = os.environ.get("MOWEN_BROWSER_WORKSPACE") \
    or os.environ.get("BH_AGENT_WORKSPACE") \
    or os.getcwd()
try:
    os.makedirs(WORKSPACE, exist_ok=True)
except Exception:
    WORKSPACE = os.getcwd()

_global = {"pw": None, "browser": None, "ctx": None, "page": None}


def _ensure_page():
    g = _global
    if g["page"] is None:
        from playwright.sync_api import sync_playwright
        g["pw"] = sync_playwright().start()
        g["browser"] = g["pw"].chromium.launch(
            headless=True,
            args=["--no-sandbox", "--disable-dev-shm-usage"],
        )
        g["ctx"] = g["browser"].new_context(viewport={"width": 1280, "height": 800})
        g["page"] = g["ctx"].new_page()
    return g["page"]


def _ensure_ctx():
    _ensure_page()
    return _global["ctx"]


def goto_url(url):
    _ensure_page().goto(url)


def wait_for_load():
    _ensure_page().wait_for_load_state("load")


def page_info():
    p = _ensure_page()
    return {"url": p.url, "title": p.title()}


def js(expr):
    # 透传给 Playwright 的 evaluate；裸函数字符串由 Playwright 负责调用。
    return _ensure_page().evaluate(expr)


def fill_input(sel, text):
    _ensure_page().fill(sel, text)


def click_at_xy(x, y):
    _ensure_page().mouse.click(x, y)


def capture_screenshot(path=None):
    p = _ensure_page()
    if not path:
        path = os.path.join(WORKSPACE, "screenshot_%d.png" % int(time.time() * 1000))
    p.screenshot(path=path)
    print(path)  # 与 browser-use 约定一致：把路径 print 到 stdout
    return path


def new_tab(url=None):
    ctx = _ensure_ctx()
    pg = ctx.new_page()
    if url:
        pg.goto(url)
    return pg


def cdp(method, params=None):
    return _ensure_ctx().send_cdp_command(method, params or {})


def ensure_real_tab():
    return _ensure_page()


def _cleanup():
    g = _global
    try:
        if g["browser"] is not None:
            g["browser"].close()
    except Exception:
        pass
    try:
        if g["pw"] is not None:
            g["pw"].stop()
    except Exception:
        pass


def main():
    code = sys.stdin.read()
    helpers = {
        "goto_url": goto_url,
        "wait_for_load": wait_for_load,
        "page_info": page_info,
        "js": js,
        "fill_input": fill_input,
        "click_at_xy": click_at_xy,
        "capture_screenshot": capture_screenshot,
        "new_tab": new_tab,
        "cdp": cdp,
        "ensure_real_tab": ensure_real_tab,
        "WORKSPACE": WORKSPACE,
    }
    ns = dict(helpers)
    rc = 0
    try:
        exec(code, ns)
    except SystemExit as e:
        rc = e.code if isinstance(e.code, int) else 1
    except Exception:
        traceback.print_exc()
        rc = 1
    finally:
        _cleanup()
    sys.exit(rc)


if __name__ == "__main__":
    main()
