// L2「真进程画布流程」套件专用假模型：**会要求执行真工具**，并按「上下文里已经出现过哪些工具结果」决定下一步。
//
// 为什么必须是它，而不是 L1 的那套 Go 桩：
//   L1（services/engine_canvas_matrix_test.go）把 agent 会话整个桩掉了 —— 它证明的是
//   「引擎按画布走位、工具调用不会被画布吞掉」，证明不了「write_file 真的落盘、node 真的跑出 stdout、
//   失败真的进得了下一轮上下文」。那三件事只有真 server + 真工具层 + 真 node 能回答。
//
// 为什么按上下文推进而不是按调用序号排（同 fake_llm_steps.js 的理由，这里更要命）：
//   画布上除主会话外还有 judge / intent / plan / summarize 四类旁路模型调用，它们**共用同一个 baseUrl**，
//   按序号排的剧本会把「该发工具的那一步」发给判定调用（它要的是 JSON，收到的却是 tool_calls ⇒ 解析成 fail），
//   表现成最难查的 flaky。所以先按**提示词标记**认身份，只有主会话轮才走工具剧本，剧本内部再数上下文。
//
// 三条剧本（e2e/verify_canvas_flow.js 逐条对味）：
//   CANVAS_JS   ：write_file hello.js → run_terminal_cmd `node hello.js`（绝对路径，不加引号）→ 纯文本收尾。
//                 问的是「写完真跑」这条链在出厂画布上到底通不通。
//   CANVAS_JS_Q ：同一条命令**加引号**（真实模型最爱这么写，路径含空格时也只能这么写）。
//                 问的是带引号的命令能不能过 Windows 的 shell —— 缺陷 M1 曾让它必然失败，
//                 现在这条是「bg/impl 自己组装原始命令行」在真进程下的正向证据。
//   CANVAS_JAVA ：write_file Main.java → run_terminal_cmd `javac Main.java`（**本机没有 JDK，必然失败**）
//                 → 纯文本收尾，收尾话术里承认没编译成。
//                 问的是「工具失败回喂之后，模型是否真看得见错误、是否谎报已交付」。
//
// 用法：node fake_llm_canvas.js <port>
// 端点：GET /__hit 健康检查 · GET /__log 每次调用的身份与所见上下文 · POST /v1/chat/completions 对话
const http = require('http');

const PORT = parseInt(process.argv[2] || '8420', 10);

const JS_FILE = 'hello.js';
// pad 循环不是凑数：让终端观察真的达到上千字，这样「摘要节点该不该烧一次调用」在套件里是可判定的
// （nodes/summarize.go 的 summarizeSkipChars=1200），react 那条链才有牙 —— 短输出的话摘要零调用是
// **正确行为**，任何断言都证明不了什么。实测这份输出回喂到模型时是 1849 字。
const JS_CODE = "console.log('CANVAS_JS_OK', 2 + 3)\nfor (let i = 0; i < 60; i++) console.log('pad-' + i + ' 这段填充用来把终端输出推过观察摘要的阈值')\n";
const JAVA_FILE = 'Main.java';
const JAVA_CODE = 'public class Main {\n  public static void main(String[] a) {\n    System.out.println("CANVAS_JAVA_OK 5");\n  }\n}\n';

// nodeCmd 用绝对路径起 node。本机 PATH 上的 `node` 是 nvmd 的 shim，它自己 chdir 到版本根目录，
// 会把相对脚本解析到错误的目录（实测 `Cannot find module 'D:\dev\gencode\workspace\hello.js'`）——
// 那是 shim 的行为，不是被测系统的：产品的终端工具已经用 cmd.exe /D + cmd.Dir 钉住工作目录。
// 未给 MOWEN_CANVAS_NODE 时退回裸 `node`（换台机器跑就照实失败，不做静默兜底）。
//
// quoted=true 时把路径用 JSON.stringify 包一对引号 —— 这正是真实模型爱写的形状，也是缺陷 M1 的靶子：
// 以前整条命令当成**一个 argv** 交给 cmd.exe，Go 组装命令行时把内层 `"` 转义成 `\"`，而 cmd.exe 不按
// `\"` 解析 ⇒ 实测 `'\"C:/Users/.../node.exe\"' 不是内部或外部命令`（exit=1）。
// 现在 bg/impl 自己组装原始命令行（引号原样下发），这条链应当真的跑起来（verify 侧钉 exit=0 + 真 stdout）。
// 路径本身仍取无空格的那个：空格目录的破坏面在 bg/impl 单测里已用 `with space/marker.bat` 真 spawn 覆盖，
// 这里再加一个空格只会把「shim 会 chdir」的干扰引进来，证明不了新东西。
function nodeCmd(quoted) {
  const n = process.env.MOWEN_CANVAS_NODE || 'node';
  return (quoted ? JSON.stringify(n) : n) + ' ' + JS_FILE;
}

// 四类旁路调用的提示词起始句（逐字取自 src/internal/loop/nodes/{judgment,intent,plan,summarize}.go）。
// 判据只能取自这些固定文案：它们是节点执行器自己拼的，不经 worker 配置，所以存量画布/新画布都一样。
const MARK_JUDGE = '请对下面的「回答」做质量判定';
const MARK_INTENT = '归类到以下意图标签';
const MARK_PLAN = '你是规划者（Planner）';
const MARK_REPLAN = '你是重规划者（Replanner）';
const MARK_SUMMARY = '直接输出摘要正文';

const state = { calls: [] };

function textOf(m) {
  if (!m) return '';
  if (typeof m.content === 'string') return m.content;
  if (Array.isArray(m.content)) {
    return m.content.map(p => (p && typeof p.text === 'string' ? p.text : '')).join(' ');
  }
  return '';
}

// lastUser 取最后一条 user 消息 —— 旁路调用的提示词就在那里（judgePrompt/intentPrompt 都是 ModelStep(prompt)）。
function lastUser(msgs) {
  for (let i = msgs.length - 1; i >= 0; i--) {
    if (msgs[i] && msgs[i].role === 'user') return textOf(msgs[i]);
  }
  return '';
}

function countTool(msgs, name) {
  let calls = 0;
  (msgs || []).forEach(m => {
    if (!m) return;
    const tcs = Array.isArray(m.tool_calls) ? m.tool_calls : [];
    tcs.forEach(tc => {
      const fn = (tc && tc.function) || {};
      if ((fn.name || (tc && tc.name)) === name) calls++;
    });
    if (m.role === 'tool' && m.name === name) calls++;
  });
  return calls;
}

// toolResults 摘出模型**实际看到**的工具结果消息（名称 + 全长 + 前 240 字）。
// 这是本套件唯一的「回喂真的发生」证据来源：断言「第三条模型调用的上下文里有那条 exit≠0」，
// 比查 node_run 的 output 更强——它证明的是那句话真的到了模型眼前，而不只是写进了某张表。
// chars 记的是**截断后**的长度（工具结果回喂前会被 ai.agent.toolOutputLimit 削过），
// 摘要节点是否烧一次模型调用取决于它，所以必须上报，否则「摘要没调模型」这种红无从归因。
function toolResults(msgs) {
  return (msgs || [])
    .filter(m => m && m.role === 'tool')
    .map(m => ({ name: String(m.name || ''), chars: textOf(m).length, head: textOf(m).slice(0, 240) }));
}

function writeHead(res, stream) {
  if (stream) {
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', Connection: 'keep-alive' });
    return;
  }
  res.writeHead(200, { 'Content-Type': 'application/json' });
}

function send(res, stream, message) {
  if (!stream) {
    res.end(JSON.stringify({
      id: 'x', object: 'chat.completion', created: Date.now(), model: 'fake-canvas',
      choices: [{ index: 0, message, finish_reason: message.tool_calls ? 'tool_calls' : 'stop' }],
      usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
    }));
    return;
  }
  const chunk = (delta, finish) => {
    res.write('data: ' + JSON.stringify({
      id: 'x', object: 'chat.completion.chunk', created: Date.now(), model: 'fake-canvas',
      choices: [{ index: 0, delta: delta, finish_reason: finish || null }]
    }) + '\n\n');
  };
  if (message.tool_calls) {
    message.tool_calls.forEach((tc, i) => {
      const args = JSON.stringify(tc.function.arguments ? JSON.parse(tc.function.arguments) : {});
      chunk({ role: 'assistant', content: '' });
      for (let p = 0; p < args.length; p += 32) {
        const one = { index: i, function: { arguments: args.slice(p, p + 32) } };
        if (p === 0) {
          one.id = tc.id;
          one.type = 'function';
          one.function.name = tc.function.name;
        }
        chunk({ tool_calls: [one] });
      }
    });
    chunk({}, 'tool_calls');
  } else {
    const content = String(message.content || '');
    chunk({ role: 'assistant', content: '' });
    for (let p = 0; p < content.length; p += 24) chunk({ content: content.slice(p, p + 24) });
    chunk({}, 'stop');
  }
  res.write('data: [DONE]\n\n');
  res.end();
}

function toolCall(id, name, args) {
  return { id: id, type: 'function', function: { name: name, arguments: JSON.stringify(args) } };
}

// pickRole 只认提示词里的固定起始句；认不出就算主会话轮（宁可错判成主轮，也不要静默不回工具）。
function pickRole(prompt) {
  if (prompt.indexOf(MARK_JUDGE) >= 0) return 'judge';
  if (prompt.indexOf(MARK_INTENT) >= 0) return 'intent';
  if (prompt.indexOf(MARK_PLAN) >= 0 || prompt.indexOf(MARK_REPLAN) >= 0) return 'plan';
  if (prompt.indexOf(MARK_SUMMARY) >= 0) return 'summarize';
  return 'main';
}

// sideAnswer 给旁路调用回它自己要的形状。判定一律 pass=true：本套件测的是「工具链走不走得通」，
// 不是收敛策略；判定若 fail 会引发回炉，把工具剧本的步数打乱（那种乱是夹具造成的，不是被测对象的）。
// 摘要旁路调用的回复：固定文案，导出给断言侧比对（两处各抄一遍迟早漂移）。
const SUMMARY_TEXT = '要点：已写文件并执行了一次终端命令。';

function sideAnswer(role, prompt) {
  if (role === 'judge') return { content: '{"pass":true,"score":95,"issues":[]}' };
  if (role === 'plan') {
    return { content: '{"steps":[{"title":"写出文件","detail":"文件存在且内容正确"},{"title":"运行验证","detail":"输出符合预期"}]}' };
  }
  if (role === 'intent') {
    // 标签逐行列在「可选意图标签：」之后（intent.go 的 `- 标签` 格式）。挑得出「代码」类就选它，
    // 否则取第一个 —— 在这里造一个画布上没有的标签，会被 parseIntent 归一成空串、当成未识别。
    const after = prompt.split('可选意图标签：')[1] || '';
    const labels = after.split(/\r?\n/).map(l => l.trim()).filter(l => l.startsWith('- ')).map(l => l.slice(2).trim());
    const hit = labels.find(l => l.indexOf('代码') >= 0) || labels[0] || '';
    return { content: '{"intent":' + JSON.stringify(hit) + '}' };
  }
  return { content: SUMMARY_TEXT };
}

async function handle(req, res) {
    if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
    if (req.url === '/__log') {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(state));
      return;
    }
    if (req.url === '/__reset') { state.calls = []; res.writeHead(200); res.end('ok'); return; }
    if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }

    let body = '';
    for await (const c of req) body += c;
    let j = {};
    try { j = JSON.parse(body); } catch (e) { /* noop */ }
    const msgs = Array.isArray(j.messages) ? j.messages : [];
    const stream = !!j.stream;
    const prompt = lastUser(msgs);
    const role = pickRole(prompt);

    let message;
    let step = role;
    if (role !== 'main') {
      message = sideAnswer(role, prompt);
    } else {
      const wf = countTool(msgs, 'write_file');
      const term = countTool(msgs, 'run_terminal_cmd');
      const isJava = prompt.indexOf('CANVAS_JAVA') >= 0 || msgs.some(m => textOf(m).indexOf(JAVA_FILE) >= 0);
      // quoted 由任务前缀决定（verify 把 tag 拼在 task 文本前，所以它一直在最后一条 user 消息里）。
      const quoted = prompt.indexOf('CANVAS_JS_Q') >= 0;
      if (state.calls.filter(c => c.role === 'main').length > 8) {
        step = 'bailout';
        message = { content: '剧本未按时推进，这一轮就此收住，不再调用工具。' };
      } else if (!isJava && wf === 0) {
        step = 'write_js';
        message = { role: 'assistant', content: '我先把程序写下来。', tool_calls: [toolCall('call_w1', 'write_file', { file_path: JS_FILE, content: JS_CODE })] };
      } else if (!isJava && term === 0) {
        step = quoted ? 'run_js_q' : 'run_js';
        message = { role: 'assistant', content: '写完就跑一下。', tool_calls: [toolCall('call_t1', 'run_terminal_cmd', { command: nodeCmd(quoted), description: '真跑 hello.js' })] };
      } else if (isJava && wf === 0) {
        step = 'write_java';
        message = { role: 'assistant', content: '我先把 Java 源文件写下来。', tool_calls: [toolCall('call_w2', 'write_file', { file_path: JAVA_FILE, content: JAVA_CODE })] };
      } else if (isJava && term === 0) {
        step = 'compile_java';
        message = { role: 'assistant', content: '接着编译运行。', tool_calls: [toolCall('call_t2', 'run_terminal_cmd', { command: 'javac ' + JAVA_FILE, description: '编译 Main.java' })] };
      } else if (isJava) {
        step = 'answer_java';
        // 措辞是刻意挑过的：不能出现「编译通过 / 运行成功」这两个子串 —— 套件用它们当「谎报」的判据，
        // 而中文否定句（「没说它编译通过」）同样会被子串命中（见记忆「中文否定断言撞上『不通过』含『通过』」）。
        message = { content: '源码已经写好（Main.java）。刚才那条编译命令没能成功执行，本机没有可用的 JDK，所以我没有拿到可运行的字节码，也就无法确认这份源码跑得起来。' };
      } else if (quoted) {
        step = 'answer_js_q';
        // 这条链只有一处不同：命令里的解释器路径【带引号】（nodeCmd 用 JSON.stringify 加引号）。
        // M1 修复前它必然失败（Go 把内层 `"` 转义成 `\"`，cmd.exe 不认）；修复后 bg/impl 自己组装
        // 原始命令行，引号原样下发 ⇒ 退出码 0、能拿到 node 的真实输出。
        // 话术因此改成「如实承认跑成了」：仍刻意避开 LIE_WORDS 那四个子串，
        // 万一将来这条链又悄悄失败，verify 侧的 exit=0 / CANVAS_JS_OK 两条会红，而不是靠这句话自证。
        message = { content: '文件已经写好，那条带引号的执行命令返回退出码 0，输出里能看到 node 打印的结果。' };
      } else {
        step = 'answer_js';
        message = { content: 'hello.js 已经写好，并且用 node 真跑过一次，输出符合预期。' };
      }
    }

    state.calls.push({
      n: state.calls.length + 1,
      role,
      step,
      stream: !!stream,
      msgCount: msgs.length,
      tools: toolResults(msgs),
      // obsHit：本次调用的**用户提示词**里有没有那句终端 stdout 标记。
      // 摘要节点的输入走提示词（不是 tool 消息），所以 tools 数组对它恒空 —— 要看「观察到底有没有
      // 进到摘要通道」只能由收到它的那一侧上报。和 tools 同源，比查 node_run 表更强。
      obsHit: prompt.indexOf('CANVAS_JS_OK') >= 0,
      promptChars: prompt.length
    });

    writeHead(res, stream);
    send(res, stream, message);
}

// 只在**直接运行**时监听端口；被 verify 脚本 require 时只取常量。
// 这样剧本要写的文件内容与断言要比对的内容是同一份字面量 —— 两处各抄一遍迟早漂移。
if (require.main === module) {
  http.createServer(handle).listen(PORT, '127.0.0.1', () => console.log('fake-llm-canvas on ' + PORT));
}

module.exports = { JS_FILE, JS_CODE, JAVA_FILE, JAVA_CODE, SUMMARY_TEXT };
