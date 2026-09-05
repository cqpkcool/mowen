/**
 * e2e/lib/dom-mock.js — 浏览器内路由拦截 mock。
 *
 * 【平移来源】opencode 的 packages/app/e2e/utils/mock-server.ts（mockOpenCodeServer）。
 *   思路：用 page.route('**\/*') 在**浏览器进程内**把 API 请求就地 fulfill，
 *   完全不启动后端。这样纯 UI 用例不需要起 fake_llm_server + server.exe，
 *   省掉 free_port / 就绪探测 / 端口清理 / rootDir 身份校验那一整套编排，
 *   从根上消灭「上一轮孤儿进程导致跑在旧库上」这类 flake。
 *
 * 【适用边界】只适合**不校验真实后端行为**的纯 UI 用例（渲染、交互、样式）。
 *   凡是要验证落库（worker.db）、真实 SSE 帧序、评审链路的用例，
 *   仍应走 run_*.sh 起的真服务 + fake_llm_server。
 *
 * 匹配语义（详见 pathMatches）：字符串为**精确**匹配，以 '*' 结尾为前缀匹配，
 *   也支持 RegExp 与自定义函数。例：
 *   { match: '/api/ai/workers' }        精确命中该路径
 *   { match: '/api/ai/reviewers/*' }    前缀命中该目录下所有路径
 *   { match: /^\/api\/ai\/sessions/ }   正则命中
 *
 * 用法：
 *   const { mockApi, unmock, json, text, sse } = require('./lib/dom-mock');
 *   await mockApi(page, {
 *     origin: 'http://127.0.0.1:18173',
 *     routes: [
 *       { match: '/api/ai/workers', respond: () => json({ ok: true, data: [...] }) },
 *       { match: /^\/api\/ai\/sessions/, method: 'POST', respond: ({ body }) => json({ ok: true, data: { id: 's1' } }, 201) },
 *     ],
 *     unmatched: 'fallback',   // 未命中：fallback(打真服务) | empty(空 JSON) | abort(中断)
 *   });
 *   await page.goto('http://127.0.0.1:18173/');
 *   await unmock(page);        // 可选：卸载拦截
 */

/** 构造 JSON 响应。 */
function json(data, status, headers) {
  return { status: status || 200, json: data, headers: headers || {} };
}

/** 构造纯文本响应。 */
function text(body, status, headers, contentType) {
  return { status: status || 200, text: body, contentType: contentType || 'text/plain', headers: headers || {} };
}

/** 构造 SSE 响应（把事件数组序列化成 text/event-stream）。 */
function sse(events, status, headers) {
  const body = (events || [])
    .map((e) => 'data: ' + (typeof e === 'string' ? e : JSON.stringify(e)) + '\n\n')
    .join('');
  return { status: status || 200, text: body || ': ok\n\n', contentType: 'text/event-stream', headers: headers || {} };
}

/** 构造空 204 响应（常用于 POST/PUT 的「已接收，无内容」）。 */
function noContent(headers) {
  return { status: 204, headers: headers || {} };
}

const CORS_HEADERS = {
  'access-control-allow-origin': '*',
  'access-control-allow-headers': '*',
  'access-control-allow-methods': 'GET,POST,PUT,PATCH,DELETE,OPTIONS',
};

function safeJSON(raw) {
  if (!raw) return undefined;
  try {
    return JSON.parse(raw);
  } catch (e) {
    return undefined;
  }
}

function fulfill(route, res) {
  const headers = Object.assign({}, CORS_HEADERS, res.headers || {});
  const status = res.status || 200;

  if (res.json !== undefined) {
    return route.fulfill({
      status,
      contentType: 'application/json',
      headers,
      body: JSON.stringify(res.json),
    });
  }
  if (res.text !== undefined) {
    return route.fulfill({
      status,
      contentType: res.contentType || 'text/plain',
      headers,
      body: res.text,
    });
  }
  if (res.body !== undefined) {
    return route.fulfill({
      status,
      contentType: res.contentType || 'application/octet-stream',
      headers,
      body: res.body,
    });
  }
  return route.fulfill({ status, headers });
}

/**
 * 路径匹配语义：
 *   - RegExp        → test(pathname)
 *   - 字符串以 '*' 结尾 → 前缀匹配（'/api/ai/*' 命中 '/api/ai/x' 与 '/api/ai/x?a=1'）
 *   - 其它字符串     → **精确**匹配
 *   - 函数           → 自行判断
 *
 * 【坑】不要用「startsWith 即命中」的朴素前缀匹配：那样 match:'/' 会命中所有路径
 *   （'/api/x'.startsWith('/') 恒真），首页路由会静默吃掉全部 API 请求。
 *   所以前缀必须显式写 '*'。
 */
function pathMatches(match, pathname) {
  if (match instanceof RegExp) return match.test(pathname);
  if (typeof match === 'string') {
    if (match.endsWith('*')) return pathname.startsWith(match.slice(0, -1));
    return pathname === match;
  }
  if (typeof match === 'function') return !!match(pathname);
  return false;
}

/**
 * 在浏览器内拦截 API 请求。
 *
 * @param {import('playwright').Page} page
 * @param {object} cfg
 * @param {string} [cfg.origin]        只拦截该 origin（如 'http://127.0.0.1:18173'）；
 *                                     不传则拦截所有请求（含静态资源，谨慎）。
 * @param {Array}  cfg.routes          路由表，按数组顺序匹配，命中即返回。
 *                                     每项 { method?, match, respond(ctx) }
 *                                     ctx = { url, pathname, method, body, headers }
 * @param {'fallback'|'empty'|'abort'} [cfg.unmatched='fallback'] 未命中时的行为
 * @param {boolean} [cfg.cors=true]    是否自动加 CORS 头
 * @param {(info:{pathname:string,method:string})=>void} [cfg.onRequest] 请求观测钩子
 * @returns {Promise<{count:()=>number, seen:()=>Array, routes:Array, dispose:()=>Promise<void>}>}
 */
async function mockApi(page, cfg) {
  const options = cfg || {};
  const routes = options.routes || [];
  const unmatched = options.unmatched || 'fallback';
  const cors = options.cors !== false;
  const seen = [];
  // 归一化 origin：去掉尾斜杠，避免调用方传入 'http://host:port/' 而 url.origin 恒为 'http://host:port' 导致永远不匹配。
  const origin = options.origin ? String(options.origin).replace(/\/+$/, '') : null;

  const handler = async (route, request) => {
    let url;
    try {
      url = new URL(request.url());
    } catch (e) {
      return route.fallback();
    }

    // 只拦 API：默认放过静态资源（html/js/css/png），除非显式指定 origin 且不含静态前缀
    if (origin && url.origin !== origin) return route.fallback();

    const method = request.method();
    if (method === 'OPTIONS') {
      return cors ? route.fulfill({ status: 204, headers: CORS_HEADERS }) : route.fallback();
    }

    const ctx = {
      url,
      pathname: url.pathname,
      method,
      body: safeJSON(request.postData()),
      rawBody: request.postData(),
      headers: request.headers(),
    };

    seen.push({ pathname: ctx.pathname, method });
    if (options.onRequest) {
      try {
        options.onRequest({ pathname: ctx.pathname, method });
      } catch (e) {
        /* 观测钩子不该影响测试 */
      }
    }

    for (const r of routes) {
      if (r.method && String(r.method).toUpperCase() !== method.toUpperCase()) continue;
      if (!pathMatches(r.match, ctx.pathname)) continue;
      let res;
      try {
        res = await r.respond(ctx);
      } catch (e) {
        // mock 自身出错 → 明确返回 500，别让页面挂在那里等超时
        console.warn('[dom-mock] 路由处理异常 ' + ctx.pathname + ': ' + ((e && e.message) || e));
        return route.fulfill({
          status: 500,
          contentType: 'application/json',
          headers: cors ? CORS_HEADERS : {},
          body: JSON.stringify({ ok: false, error: 'mock handler error: ' + ((e && e.message) || e) }),
        });
      }
      if (!res) continue; // respond 返回 falsy → 视作未命中，继续匹配
      return fulfill(route, cors ? res : Object.assign({}, res, { headers: res.headers || {} }));
    }

    // 未命中
    if (unmatched === 'abort') return route.abort();
    if (unmatched === 'empty') {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        headers: cors ? CORS_HEADERS : {},
        body: JSON.stringify({ ok: true, data: null }),
      });
    }
    return route.fallback();
  };

  await page.route('**/*', handler);

  return {
    /** 已拦截的请求数 */
    count: () => seen.length,
    /** 已拦截请求明细 [{pathname, method}] */
    seen: () => seen.slice(),
    routes,
    dispose: async () => unmock(page, handler),
  };
}

/** 卸载由 mockApi 注册的拦截器。 */
async function unmock(page, handler) {
  try {
    if (handler) await page.unroute('**/*', handler);
    else await page.unroute('**/*');
  } catch (e) {
    /* 页面已关闭时忽略 */
  }
}

module.exports = {
  mockApi,
  unmock,
  json,
  text,
  sse,
  noContent,
};
