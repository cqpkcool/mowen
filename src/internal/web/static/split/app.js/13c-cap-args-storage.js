// ============================================================ 测试工具弹窗：参数存档（localStorage）
//
// 为什么单独一个分片：13-capability-selftest.js 已经 900+ 行，贴着 1,000 行体量围栏
// （repo_size_fence_test.go），这一族（键、页签归属、读、写、卡片头上的状态字）另放。
//
// 用户口径逐字：「每一个函数的测试按钮后增加一个保存按钮，能把用户录入数据保存到前端 storage 里，
// 下次点开前端如果有数据就加载前端页面存储的数据，key 用页面名+函数名」。
// 于是「页面」= 弹窗的三个页签（工具 / 技能 / MCP），键 = mowen.captest.args.<页签>.<函数名>。
//
// 三条形状约束（改之前先看清自己会撞哪一条）：
// ① 页签归属只有一处算法（capArgsPageOf）：列表过滤与存档键共用。两处各数一遍的话
//    「存进 skills/foo、点开按 tools 找」会静默对不上，用户只觉得保存没生效。
// ② 后端零参与：只写 localStorage。测试参数里常有真实绝对路径、机器名甚至密钥形状，
//    不进 DB 也不进 config.properties。
// ③ 每一条静默路径都要在卡片头上显形：没存（解析失败/存储不可用）、存了（报键名）、
//    载入的是本机那份而不是 demo——否则「保存」这颗钮和没按一样看不出来。

  // LS_CAP_ARGS_PREFIX 存档键的前缀。整族共用一个前缀，将来要清档就按它扫一遍键。
  var LS_CAP_ARGS_PREFIX = 'mowen.captest.args.';

  /** capArgsPageOf 这枚工具住在测试弹窗的哪个页签：'skills' | 'mcp' | 'tools'（缺省）。
   *  判据与 renderCapabilityList 的过滤同源：group 为 'skill'/'mcp' 的各占一页，其余全在「工具」。 */
  function capArgsPageOf(t) {
    var g = (t && t.group) || '';
    if (g === 'skill') return 'skills';
    if (g === 'mcp') return 'mcp';
    return 'tools';
  }

  /** capArgsKeyOf 存档键 = 前缀 + 页签名 + '.' + 函数名（用户口径逐字）。改名即换键，不做迁移。 */
  function capArgsKeyOf(t) {
    return LS_CAP_ARGS_PREFIX + capArgsPageOf(t) + '.' + ((t && t.name) || '');
  }

  /** capArgsKeyName 键里「页签/函数名」那一段，用于把「存到哪儿了」直接写在界面上。 */
  function capArgsKeyName(t) {
    return capArgsPageOf(t) + '/' + ((t && t.name) || '');
  }

  /** setCapArgsNote 把存档状态写在参数卡片头上。cls：'' | 'ok' | 'err'。 */
  function setCapArgsNote(text, cls) {
    var n = $('#ctArgsNote');
    if (!n) return;
    n.textContent = text || '';
    n.classList.toggle('ok', cls === 'ok');
    n.classList.toggle('err', cls === 'err');
  }

  /** clearCapArgsNote 参数一改就把「已保存」那句话收掉：留着它会让用户以为刚改的值也存过了。 */
  function clearCapArgsNote() {
    setCapArgsNote('', '');
  }

  /** readCapArgs 读本机存档 → {state:'none'|'ok'|'bad', args, reason}。
   *  'none'（没存过）回落 demo 是正常路径；'bad'（读不出 / 不是合法 JSON / 不是对象）必须报出来，
   *  静默当没存过等于把坏档藏起来。 */
  function readCapArgs(t) {
    var raw = null;
    try {
      raw = localStorage.getItem(capArgsKeyOf(t));
    } catch (e) {
      return { state: 'bad', reason: '本机存储读不出（隐私模式或配额）' };
    }
    if (raw === null || raw === undefined || raw === '') return { state: 'none' };
    var obj = null;
    try {
      obj = JSON.parse(raw);
    } catch (e) {
      return { state: 'bad', reason: '本机存档不是合法 JSON' };
    }
    if (obj === null || typeof obj !== 'object' || Array.isArray(obj)) {
      return { state: 'bad', reason: '本机存档不是参数对象' };
    }
    return { state: 'ok', args: obj };
  }

  /** showCapArgsLoaded 选中一项工具后，把「这份参数是从哪来的」报到卡片头上。 */
  function showCapArgsLoaded(t, stored) {
    if (stored.state === 'ok') {
      setCapArgsNote('已载入本机保存的参数：' + capArgsKeyName(t), 'ok');
      return;
    }
    if (stored.state === 'bad') {
      setCapArgsNote(stored.reason + '，已按 demo 打开', 'err');
      return;
    }
    setCapArgsNote('', '');
  }

  /** saveCapArgs 「保存」那颗钮：把当前参数（表单/JSON 两个模式共用的那份文本框）写进 localStorage。
   *  只认对象：空文本按 {} 存；解析失败、不是对象、存储不可用都直接说明「未保存」，不写半坏的那份。 */
  function saveCapArgs() {
    if (!capCurrentTool) {
      setCapArgsNote('先选择一项工具', 'err');
      return;
    }
    if (capMode === 'form') syncFormToJson();
    var ta = $('#ctArgs');
    var raw = ta ? ta.value : '';
    var args = null;
    try {
      args = (raw && raw.trim()) ? JSON.parse(raw) : {};
    } catch (e) {
      setCapArgsNote('参数 JSON 解析失败，未保存', 'err');
      return;
    }
    if (args === null || typeof args !== 'object' || Array.isArray(args)) {
      setCapArgsNote('参数必须是 JSON 对象，未保存', 'err');
      return;
    }
    try {
      localStorage.setItem(capArgsKeyOf(capCurrentTool), JSON.stringify(args));
    } catch (e) {
      setCapArgsNote('本机存储不可用（配额或隐私模式），未保存', 'err');
      return;
    }
    setCapArgsNote('已保存到本机：' + capArgsKeyName(capCurrentTool), 'ok');
  }
