// OpenAI 兼容假模型（角色预设 AI 新建专用）：真的吐 tool_calls，而不是回声文本。
//
// 用法：node fake_llm_preset.js <port> <delayMs>
//
// 为什么单独一个文件而不改 fake_llm.js：那一份是「按 SLOW/FAST 吐字」的通用回声模型，
// 六七套 e2e 靠它的内容格式过断言，往里塞 function calling 分支等于给它们埋雷。
//
// 三个刻意设计：
//   1. arguments 里的 name 故意 **不等于** 用户输入的角色名。处理器规定 name 一律以用户输入
//      为准，所以界面上建出来的那条必须叫用户打的那个字 —— 这一条只有真跑一遍才验得出来。
//   2. defaultTools 里混一个注册表里不存在的名字（e2e_not_a_real_tool）。求交之后它必须被丢掉
//      并通过 droppedTools 播报出来；漏丢 = 存进一个界面上勾不出的工具名。
//   3. delayMs 是真的等待：前端「生成中」锁按钮、以及「重名要在调模型之前拦下」这两件事
//      都只能靠时间差证明（秒回的话两者长得一模一样）。
//   4. user 消息里含 E2E-NO-TOOLCALL 时只回自然语言 —— 演「模型压根不按 function calling 走」，
//      服务端必须报错且一行都不落库。
//   5. user 消息里含 E2E-CANVAS=<值> 时把 loopType 吐成那个值（不给标记就吐 react）。
//      画布一致性闸的四种后果（补齐 / 关工具 / 类型不认识 / 不表态）只能靠「模型给了什么」
//      来驱动，而这份假模型的 arguments 本来是一封死的模板 —— 标记开在补充说明那一格里，
//      验证脚本就能按用例逐格换画布类型，不必为每格再起一个假模型。
const http = require('http');

const PORT = parseInt(process.argv[2] || '8424', 10);
const DELAY = parseInt(process.argv[3] || '1200', 10);
// DEFAULT_LOOP_TYPE 没打 E2E-CANVAS 标记时模型选的画布：react 是「follow」档（节点不写工具白名单），
// 一致性闸对它一个字都不动，于是「默认工具恰好是模型给的那两项」这类既有断言继续成立。
const DEFAULT_LOOP_TYPE = 'react';

const sleep = (ms) => new Promise(r => setTimeout(r, ms));

const PRESET_PROMPT = [
  '你是一名资深角色设计师，专门把一句话角色名扩成可直接上岗的角色卡。',
  '',
  '工作风格：',
  '- 先确认这个角色的产出物，再决定它需要哪些读写与执行能力',
  '- 每次改动都留下可核对的依据，不做无来由的假设',
  '边界：不越权访问工作区之外的文件，不调用与当前任务无关的工具。'
].join('\n');

// buildArguments 造一次 create_role_preset 的调用参数。name 故意与用户输入不同（见文件头 1）。
// loopType 由用户补充说明里的 E2E-CANVAS 标记决定（见文件头 5）——没标记时给 react，
// 那是「follow」档画布（节点上不写工具白名单），一致性闸一个字都不会动，
// 于是「默认工具恰好是模型给的那两项」这类既有断言继续成立。
function buildArguments(loopType) {
  return JSON.stringify({
    name: '模型擅自改的名字',
    role: '假模型生成的角色定位',
    systemPrompt: PRESET_PROMPT,
    mode: 'plan',
    loopType: loopType,
    defaultTools: ['read_file', 'grep', 'e2e_not_a_real_tool']
  });
}

// lastUserText 取最后一条 user 消息正文：标记就写在那里（处理器把「用户补充说明」原样拼进 prompt）。
function lastUserText(j) {
  const msgs = Array.isArray(j.messages) ? j.messages.filter(m => m && m.role === 'user') : [];
  return String((msgs.pop() || {}).content || '');
}

// pickLoopType 读出 E2E-CANVAS=<值> 标记。值可以是一个根本不存在的类型名——那正是
// 「AI 给了个认不出的画布」这一格要演的东西，这里照原样吐回去，别替服务端做判断。
function pickLoopType(userText) {
  const m = /E2E-CANVAS=([A-Za-z0-9_\-]+)/.exec(userText || '');
  return m ? m[1] : DEFAULT_LOOP_TYPE;
}

function hasPresetTool(j) {
  return Array.isArray(j.tools) && j.tools.some(t => t && t.function && t.function.name === 'create_role_preset');
}

// 只有「被要求必须调这颗工具」时才吐 tool_calls；其余请求（worker 自己的对话）回文本。
function wantsToolCall(j) {
  return hasPresetTool(j) && j.tool_choice === 'required'
    && lastUserText(j).indexOf('E2E-NO-TOOLCALL') < 0;
}

http.createServer(async (req, res) => {
  if (req.url === '/__hit') { res.writeHead(200); res.end('ok'); return; }
  if (!req.url.endsWith('/chat/completions')) { res.writeHead(404); res.end('nf'); return; }
  let body = '';
  for await (const c of req) body += c;
  let j = {};
  try { j = JSON.parse(body); } catch (e) { /* 坏请求按普通文本回 */ }

  await sleep(DELAY);
  const base = { id: 'fake-preset', object: 'chat.completion', created: Date.now(), model: j.model || 'fake-preset' };

  if (j.stream) {
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', Connection: 'keep-alive' });
    res.write('data: ' + JSON.stringify(Object.assign({}, base, {
      object: 'chat.completion.chunk',
      choices: [{ index: 0, delta: { role: 'assistant', content: 'fake stream 文本' }, finish_reason: null }]
    })) + '\n\n');
    res.write('data: ' + JSON.stringify(Object.assign({}, base, {
      object: 'chat.completion.chunk', choices: [{ index: 0, delta: {}, finish_reason: 'stop' }]
    })) + '\n\n');
    res.write('data: [DONE]\n\n');
    res.end();
    return;
  }

  const choice = wantsToolCall(j)
    ? {
      index: 0,
      message: {
        role: 'assistant',
        content: null,
        tool_calls: [{ id: 'call_fake_1', type: 'function', function: { name: 'create_role_preset', arguments: buildArguments(pickLoopType(lastUserText(j))) } }]
      },
      finish_reason: 'tool_calls'
    }
    : { index: 0, message: { role: 'assistant', content: '好的，我直接用自然语言回答，不调用任何工具。' }, finish_reason: 'stop' };

  res.writeHead(200, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify(Object.assign({}, base, {
    choices: [choice],
    usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 }
  })));
}).listen(PORT, '127.0.0.1', () => console.log('fake-llm-preset on ' + PORT + ' delay=' + DELAY + 'ms'));
