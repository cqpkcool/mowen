/* Mowen 桌面壳的 service worker。
 *
 * 这份文件只做一件事：让页面满足「可安装」的判定，从而拿到独立窗口、任务栏身份和
 * 开始菜单项。它**不缓存任何东西**，也刻意不在 fetch 里调用 respondWith。
 *
 * 为什么不缓存：
 *   1) 全部 API 与对话流都是同源相对路径，其中流式回复走 fetch + ReadableStream 手工
 *      解析 SSE。一旦 SW 中介这些请求，响应就多过一层管道，token 有被攒成块再吐出来的
 *      风险 —— 那是用户最先看见的回归。
 *   2) 前端 bundle 是 go:embed 进二进制的，版本随 `go build` 变；StaticHandler 已经用
 *      启动时间做 ETag（Cache-Control: no-cache + 304），HTTP 层已经把重传成本降到一次
 *      条件请求。SW 再叠一层缓存只会换来「用户加载到旧页面」这一类最难查的问题。
 *
 * fetch 监听器本身必须留着：Chromium 判可安装时看的是「这个 SW 有没有挂 fetch 处理」，
 * 空监听器满足判定，同时不改变任何一次请求的路径。
 */

self.addEventListener('install', function () {
  self.skipWaiting();
});

self.addEventListener('activate', function (event) {
  event.waitUntil(self.clients.claim());
});

self.addEventListener('fetch', function () {
  /* 故意留空：见文件头第 2 段。不要在这里加 respondWith。 */
});
