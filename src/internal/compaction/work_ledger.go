package compaction

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 工作台账（work ledger）——根治「重复做同一任务 / 反复重写同一文件」的确定性记忆。
//
// 背景（2026-09-10 事故复盘）：
//
//	长任务里，工具结果（如整份 solar-system.html 全文，数十 KB）会把上下文迅速顶到压缩阈值，
//	而 fullReplace 压缩把「我刚写了哪些文件」一并摘要掉。模型因此失忆，把工作区里自己刚产出的
//	文件当成「预存的旧文件 / 不存在」，于是从头把整个交付物再写一遍——实测同一份太阳系 HTML
//	被从零重建 4 次（856/933/885/858 行），每次重建后紧接着又触发一次压缩，形成「压缩→失忆→重写」
//	恶性循环。这不是「模型反复重写」的自我抛光，而是「压缩吃掉了产出记忆」。
//
// 解法：不靠 LLM 摘要「碰运气保留」关键事实，而是在压缩层用确定性规则抽取一份「已产出文件台账」，
// 作为独立系统消息注入并跨压缩永存。LLM 摘要可能有损/幻觉，台账不会——它只根据真实工具调用生成。
//
// 台账消息以 ledgerPrefix 开头，Compact 时先吸收历史台账（累积），再按当前工具调用增量更新，
// 最后统一重建为单条消息，避免重复与丢失。
//
// 字面量的定义在 buildmessage：面板那条「这条消息是谁造的」的判据要同时认得压缩族与记忆族，
// 而本包已 import 那个包，反向 import 会成环。这里只是别名，值一字未动。
const ledgerPrefix = buildmessage.BlockLedger

// summaryPrefix 摘要消息前缀（压缩后整段历史被替换为一条以它开头的系统消息）。
// 提为常量：台账/需求块的插入位置依赖它（紧随摘要之后），多处硬编码易走偏。
const summaryPrefix = buildmessage.BlockSummary

// readPrefix 「已读文件」清单消息前缀（P0-3）。与「已产出」台账分表两条消息：
// 语义不同（一个是「别重写」，一个是「别重读」），合并会稀释各自的警示作用。
const readPrefix = buildmessage.BlockReads

// ledgerWriteTools 参与台账的「产出型」写工具。值表示该工具是否属于「新建/整份写入」
// （true=新建，false=增量修改）。仅只读工具（read_file/list_dir/grep 等）不计入。
//
// P0-3（2026-09-11 实测修订）：全仓库扫描 services.NewBaseTool 得 39 个注册工具，
// 逐项比对后修正如下——
//   - 删除死条目 `edit_file` / `apply_patch`：**本仓库根本不存在这两个工具**，属无效配置；
//   - 新增此前遗漏的副作用工具 `create_dirs` / `create_worker` / `create_role_preset` /
//     `browser_exec` / `run_terminal_cmd`。
//
// 其中 `run_terminal_cmd` 最重要：终端命令是最常见的建文件方式，而它是旧台账的最大盲区——
// 用终端建的文件完全不进台账，等于防护失效。该工具需按命令内容判定，见 ledgerPathFromCommand。
var ledgerWriteTools = map[string]bool{
	// —— 文件/目录（有效条目，保留） ——
	"write_file":     true,  // 整份写入（新建或覆盖）
	"create_files":   true,  // 脚手架批量建档
	"search_replace": false, // 增量替换

	// —— 新增：此前遗漏的副作用工具 ——
	"create_dirs":        true,  // 建目录（重复建虽幂等，但会污染「已产出」判断）
	"create_worker":      true,  // 建 worker（非幂等，重复建会产生脏数据）
	"create_role_preset": true,  // 建角色预设（非幂等）
	"browser_exec":       false, // 浏览器副作用（页面态变更）
	"run_terminal_cmd":   false, // 任意副作用；按命令内容判定，见 ledgerPathFromCommand
}

// ledgerMediaWriteTools 媒体产出类工具：产出文件落在参数 output 上，统一按「新建」记账。
// 重复跑 = 重复烧算力并覆盖已有产出，属必须防护的副作用。
var ledgerMediaWriteTools = map[string]bool{
	"image_convert": true, "image_convert_batch": true,
	"image_resize": true, "image_resize_batch": true,
	"image_compress": true, "image_compress_batch": true,
	"image_stitch": true,
	// 程序化绘制、选区掩码与调色：这三条每次调用都在盘上新建一张图（绘制与调色还可能重跑几十秒的浮点合成），
	// 与 image_stitch 同一档副作用，漏记就等于「压缩后模型再画一遍同名文件」没人拦。
	"image_draw": true, "image_mask": true, "image_adjust": true,
	"pdf_merge":    true, "pdf_compress": true, "pdf_rotate": true,
	"pdf_extract_pages": true, "pdf_images_to_pdf": true,
	"video_cut": true, "video_compress": true, "video_to_gif": true,
	"video_extract_audio": true, "video_extract_frames": true,
	"audio_convert": true,
}

// ledgerReadTools 只读工具：记入独立的「已读」清单（对齐 pi 的 <read-files>），
// 与「已产出」分表——作用是避免压缩后模型把同一个大文件再整个读进上下文，
// 既省 token，也切断「读 → 上下文涨 → 压缩 → 再读」的抖动。
var ledgerReadTools = map[string]bool{
	"read_file": true, "list_dir": true, "grep": true,
	"doc_extract_text": true,
	"image_info": true, "pdf_page_count": true, "video_info": true,
}

// ledgerPathKeys 各写工具里承载目标路径的参数名（不同工具命名不一，全部兼容）。
// "output" 为媒体产出工具统一使用的输出路径参数；"name" 为业务实体工具（create_worker /
// create_role_preset）的唯一标识——二者均为 P0-3 新增。按优先级从高到低排列，取首个非空值。
var ledgerPathKeys = []string{"file_path", "path", "target_file", "filePath", "filename", "target_directory", "output", "name"}

// isLedgerWriteTool 判定工具名是否属于「产出型写工具」，返回 (是否写工具, 是否新建)。
// 媒体工具单列一表，此处合并判定，调用方无需区分两表。
func isLedgerWriteTool(name string) (isWrite, created bool) {
	if c, ok := ledgerWriteTools[name]; ok {
		return true, c
	}
	if _, ok := ledgerMediaWriteTools[name]; ok {
		return true, true
	}
	return false, false
}

// ledgerItem 单个文件的台账条目。
type ledgerItem struct {
	created int    // 新建/整份写入次数
	edited  int    // 增量修改次数
	note    string // 最近一次工具结果摘要（如「共 858 行 / 38080 字符」）
}

// workLedger 一份「本会话已产出文件」的确定性台账（有序，便于稳定输出）。
//
// P0-3：新增「已读清单」readOrder/readItems，与「已产出」分表。
// 目的：压缩后模型不再把同一个 2000 行源文件重新 read_file 一遍——既省 token，
// 也切断「读 → 上下文涨 → 压缩 → 再读」的抖动循环。
type workLedger struct {
	order []string
	items map[string]*ledgerItem
	// readOrder / readItems 已读文件清单（路径 → 读取次数）
	readOrder []string
	readItems map[string]int
	// repeat 疑似「被从零重复重建」的路径集合（P2-1，仅标注不拦截）
	repeat map[string]bool
	// before 既有台账块里列出的文件条数（P2-2：观测台账是否真的在跨压缩累积）
	before int
	// seenBlock 本次已从「既有台账块」读到的路径集合。它有两个用处：
	//  1. before 的去重（多条块消息里的同一路径只计一次）；
	//  2. 配合 ingest 的「块里独有 ⇒ 插到 order 最前」——块里独有条目的顺序即历史顺序。
	seenBlock map[string]bool
}

func newWorkLedger() *workLedger {
	return &workLedger{
		items:     map[string]*ledgerItem{},
		readItems: map[string]int{},
		repeat:    map[string]bool{},
		seenBlock: map[string]bool{},
	}
}

func (l *workLedger) empty() bool {
	if l == nil {
		return true
	}
	return len(l.items) == 0 && len(l.readItems) == 0
}

// touchRead 记录一次只读访问（只记「读过」，不进「已产出」清单）。
func (l *workLedger) touchRead(path string) {
	p := normalizeLedgerPath(path)
	if p == "" {
		return
	}
	if _, ok := l.readItems[p]; !ok {
		l.readOrder = append(l.readOrder, p)
	}
	l.readItems[p]++
}

// normalizeLedgerPath 台账路径归一化：压成单行、去头 ./ 与 .\、内部反斜杠统一成正斜杠、
// 折叠重复斜杠、去首尾斜杠。
//
// touch 与 buildWorkLedger 的 seen 集合必须用同一归一化，否则同一文件会因写法差异
// （如 "./a.html" 与 "a.html"）被当成两个、导致计数虚高。
//
// 内部分隔符也在这里统一（评审 D-34）：这台机器上模型两种写法都出，`src\a.html` 与
// `src/a.html` 只差一个反斜杠就会变成两行台账、各记一次「新建」，于是「这个文件写过几次」
// 被腰斩，D-27 的重复重建判定也永远凑不满两次 —— 台账的全部价值就是同一个文件的账合在一处。
// 展示形式随之变成正斜杠：Go 的 Windows 路径 API 两种分隔符都接受，工具实际写法也是这两种混用，
// 所以这不是新口径，只是把已有的两种口径折成一种。
//
// singleLine（评审 D-28）：路径会被渲染成台账的一条 `- ` 数据行，而台账下一次压缩要按行读回来。
// 参数里的 file_path 是模型写的自由文本，少了这一步，"a.html\n- evil: true" 会凭空造出一个文件条目。
func normalizeLedgerPath(p string) string {
	p = strings.TrimSpace(singleLine(p))
	p = strings.ReplaceAll(p, "\\", "/")
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	return strings.Trim(p, "/")
}

// touch 记录一次对 path 的写入（created=true 表示新建/整份写入，否则为增量修改）。
func (l *workLedger) touch(path string, created bool, note string) {
	p := normalizeLedgerPath(path)
	if p == "" {
		return
	}
	it := l.items[p]
	if it == nil {
		it = &ledgerItem{}
		l.items[p] = it
		l.order = append(l.order, p)
	}
	if created {
		it.created++
	} else {
		it.edited++
	}
	if note != "" {
		it.note = note
	}
}

// ingest 吸收一条既有台账消息的内容（跨压缩累积，解析失败的行静默跳过，不影响正确性）。
//
// 计数按**较大值**合并，不是相加（评审 D-21）。台账块里的「新建 N 次」与本轮重扫出来的
// 工具调用是**同一批写入的两种记录**——压缩并不会把块已计过的那些调用从历史里清掉
// （head 区与 tail 区都原样保留），相加就等于每压一次把次数翻一倍：实测同一条 write_file
// 逐轮 created = 1 / 2 / 3，而这个数正是 P0-3 事故复盘用来判断「是不是又在从零重建」的依据。
// 块里独有的路径（其调用已从历史里消失）照收，并整批插到 order 最前——它们必然更早，
// 而「保头 = 主交付物」依赖这个顺序。
//
// 合并取 max 而非求和的代价：当某条写入既在块里、又已被历史丢掉，而同一文件之后又出现新写入时，
// 次数会少计一次。写次数在这里是「至少写过这么多次」的下界，宁可少报也不要凭空上涨。
func (l *workLedger) ingest(content string) {
	var blockOnly []string
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "- ") {
			continue
		}
		body := strings.TrimPrefix(line, "- ")
		path := normalizeLedgerPath(body)
		created, edited := 0, 0
		note := ""
		if i := strings.Index(body, " | "); i >= 0 {
			// 块里的路径也要过同一个归一化（评审 D-34）：touch 那侧已经把 key 折成
			// 正斜杠单行形式，这里再不折，同一文件就会「块里一条、本轮一条」并存 ——
			// 台账的 key 只有一个出处，才是「同一个文件的账合在一处」的前提。
			path = normalizeLedgerPath(body[:i])
			rest := body[i+3:]
			// rest 形如：修改 3 次 | 最近: 共 858 行 / 38080 字符
			countsSeg := rest
			if j := strings.Index(rest, " | "); j >= 0 {
				countsSeg = rest[:j]
				tail := rest[j+3:]
				note = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(tail), "最近:"))
			}
			created, edited = parseLedgerCounts(countsSeg)
		}
		if path == "" {
			continue
		}
		it := l.items[path]
		if it == nil {
			it = &ledgerItem{}
			l.items[path] = it
			blockOnly = append(blockOnly, path)
		}
		if !l.seenBlock[path] {
			l.seenBlock[path] = true
			l.before++
		}
		it.created = maxInt(it.created, created)
		it.edited = maxInt(it.edited, edited)
		// 注记只在可见扫描没给出更新的一手结果时回填（块里的注记必然不比当前历史里的新）。
		if note != "" && it.note == "" {
			it.note = note
		}
	}
	if len(blockOnly) > 0 {
		l.order = append(append([]string{}, blockOnly...), l.order...)
	}
}

// parseLedgerCounts 解析「新建 1 次, 修改 3 次」形式的技术段。
func parseLedgerCounts(s string) (created, edited int) {
	for _, seg := range strings.Split(s, ",") {
		fields := strings.Fields(strings.TrimSpace(seg))
		if len(fields) < 2 {
			continue
		}
		n, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		switch fields[0] {
		case "新建":
			created += n
		case "修改":
			edited += n
		}
	}
	return
}

// 台账溢出策略：保头 + 保尾（P0-3 修正）。
// 旧实现是 `order = order[omitted:]`——只保留最近 40 个。但**最旧的往往正是主交付物**
// （任务一开始就写的主文件，之后全是增量修改），溢出时它第一个被丢，恰好丢掉最该保护的东西。
// 改为保头（主交付物）+ 保尾（最近工作），中缝显式标注省略数量。
const (
	ledgerHeadKeep = 15 // 头部保留：主交付物通常在此
	ledgerTailKeep = 25 // 尾部保留：最近的工作成果
)

// ledgerOmittedText 溢出时那一条自述，只在**真正省略的位置**出现一次。
//
// 措辞不能用「已省略」这种听起来还能取回的词：这段文本本身就是台账的存储
// （下一次压缩靠 ingest 从这里还原条目），没写进来的不是「暂时收起」而是「已经从台账消失，
// 下一次也回不来」。两个函数各写两遍同一条信息也是此前的一处浪费——台账是常驻系统消息，
// 重复的部分每轮都占额度（评审 D-17）。
func ledgerOmittedText(omitted int) string {
	return ledgerOmittedMark + strconv.Itoa(omitted) + " 项未列出（台账容量已满，后续压缩也不会恢复）……\n"
}

// ledgerOmittedMark 溢出说明的固定开头（渲染与「恰好出现一次」的断言共用一个出处）。
const ledgerOmittedMark = "……中间 "

// String 渲染「已产出」台账为可读文本（作为一条系统消息注入上下文）。
func (l *workLedger) String() string {
	if l == nil || len(l.items) == 0 {
		return ""
	}
	order := l.order
	omitted := 0
	head := order
	var tail []string
	if len(order) > ledgerHeadKeep+ledgerTailKeep {
		omitted = len(order) - ledgerHeadKeep - ledgerTailKeep
		head = order[:ledgerHeadKeep]
		tail = order[len(order)-ledgerTailKeep:]
	}
	var b strings.Builder
	b.WriteString(ledgerPrefix + " 本会话已产出的文件（自动记录，跨上下文压缩保留）：\n")
	b.WriteString("⚠️ 下列文件已存在于工作区，请勿重复创建或整份重写；如需调整，先 read_file 查看最新内容，再用 search_replace 做最小增量修改。\n")
	writeLine := func(p string) {
		it := l.items[p]
		if it == nil {
			return
		}
		var parts []string
		if it.created > 0 {
			parts = append(parts, "新建 "+strconv.Itoa(it.created)+" 次")
		}
		if it.edited > 0 {
			parts = append(parts, "修改 "+strconv.Itoa(it.edited)+" 次")
		}
		line := "- " + p
		if len(parts) > 0 {
			line += " | " + strings.Join(parts, ", ")
		}
		if it.note != "" {
			line += " | 最近: " + it.note
		}
		b.WriteString(line)
		b.WriteString("\n")
		// P2-1：命中「从零重复重建」时在条目下追加一行显式警示（只提示，不拦截）。
		if l.repeat[p] {
			b.WriteString("   ⚠️ 该文件已被整份写入多次且各次规模相近，极可能是在重复重建——" +
				"必须先 read_file 确认现有内容，只做最小增量修改，不要从头再写一遍。\n")
		}
	}
	for _, p := range head {
		writeLine(p)
	}
	if omitted > 0 {
		b.WriteString(ledgerOmittedText(omitted))
	}
	for _, p := range tail {
		writeLine(p)
	}
	return strings.TrimRight(b.String(), "\n")
}

// ReadString 渲染「已读文件」清单为可读文本（作为一条独立系统消息注入）。
// 无已读记录时返回空串（调用方据此跳过注入）。
func (l *workLedger) ReadString() string {
	if l == nil || len(l.readItems) == 0 {
		return ""
	}
	order := l.readOrder
	omitted := 0
	head := order
	var tail []string
	if len(order) > ledgerHeadKeep+ledgerTailKeep {
		omitted = len(order) - ledgerHeadKeep - ledgerTailKeep
		head = order[:ledgerHeadKeep]
		tail = order[len(order)-ledgerTailKeep:]
	}
	var b strings.Builder
	b.WriteString(readPrefix + " 本会话已读取过的文件（自动记录，跨上下文压缩保留）：\n")
	for _, p := range head {
		b.WriteString("- " + p + "\n")
	}
	if omitted > 0 {
		b.WriteString(ledgerOmittedText(omitted))
	}
	for _, p := range tail {
		b.WriteString("- " + p + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// buildWorkLedger 从消息列表构建台账（双源提取）。
//
// 双源的原因：正常链路里路径来自 assistant 的 ToolCalls 参数；但历史被摘要后，可能只剩
// 工具结果消息（其内容「已创建 xxx.html」同样带路径）。只认一种源会漏记，导致台账不全。
//
// ⚠️ 顺序（评审 D-21）：**先扫当前可见证据，后吸收既有台账块**。反过来会让块里已计过的次数
// 被仍然可见的同一批写调用再加一遍——「新建 N 次」每压一次翻一倍。
func buildWorkLedger(ms []model.ChatMessage) *workLedger {
	l := newWorkLedger()
	// 1) tool_call_id → 结果首行摘要（展示「文件多大」，增强模型对文件真实存在的感知）
	results := map[string]string{}
	for _, m := range ms {
		if m.Role == model.RoleTool && m.ToolCallID != "" {
			results[m.ToolCallID] = firstLineSnippet(m.Content, 40)
		}
	}
	// 2) 主源：扫描工具调用参数（写工具进「已产出」，只读工具进「已读」）。
	//    run_terminal_cmd 特殊处理：其副作用藏在 command 参数里，需按命令内容判定。
	seen := map[string]bool{}
	for _, m := range ms {
		for _, tc := range m.ToolCalls {
			// 2a) 只读工具 → 已读清单
			if ledgerReadTools[tc.Name] {
				if p := ledgerPathFromArgs(tc.Arguments); p != "" {
					l.touchRead(p)
				}
				continue
			}
			isWrite, created := isLedgerWriteTool(tc.Name)
			if !isWrite {
				continue
			}
			var p string
			if tc.Name == "run_terminal_cmd" {
				p, _ = ledgerPathFromCommand(ledgerCommandArg(tc.Arguments))
			} else {
				p = ledgerPathFromArgs(tc.Arguments)
			}
			if p == "" {
				continue
			}
			l.touch(p, created, results[tc.ID])
			seen[normalizeLedgerPath(p)] = true
		}
	}
	// 3) 备源：工具结果消息（历史被摘要后可能只剩结果）——仅补主源未覆盖的路径，避免重复计数。
	for _, m := range ms {
		if m.Role != model.RoleTool {
			continue
		}
		if ledgerReadTools[m.Name] {
			if p := ledgerPathFromToolResult(m.Content); p != "" {
				l.touchRead(p)
			}
			continue
		}
		isWrite, created := isLedgerWriteTool(m.Name)
		if !isWrite {
			continue
		}
		p := ledgerPathFromToolResult(m.Content)
		if p == "" || seen[normalizeLedgerPath(p)] {
			continue
		}
		l.touch(p, created, firstLineSnippet(m.Content, 40))
	}
	// 4) 吸收既有台账与已读清单（跨压缩保留的关键：不吸收就会在第二次压缩时丢掉更早的记录）。
	//    必须在可见扫描之后（见函数头上的 D-21 说明），且只做 max 合并。
	for _, m := range ms {
		if m.Role != model.RoleSystem {
			continue
		}
		if strings.HasPrefix(m.Content, ledgerPrefix) {
			l.ingest(m.Content)
		} else if strings.HasPrefix(m.Content, readPrefix) {
			l.ingestReads(m.Content)
		}
	}
	// 5) P2-1：标注「疑似从零重复重建」的路径（纯诊断，只加警示文案，绝不终止任务）。
	for _, sig := range detectRepeatRebuild(ms) {
		if sig.Similar {
			l.repeat[sig.Path] = true
		}
	}
	return l
}

// ledgerCommandArg 从 run_terminal_cmd 的参数 JSON 里取 command 字段。
func ledgerCommandArg(argJSON string) string {
	if strings.TrimSpace(argJSON) == "" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(argJSON), &m); err != nil {
		return ""
	}
	if v, ok := m["command"].(string); ok {
		return v
	}
	if v, ok := m["cmd"].(string); ok {
		return v
	}
	return ""
}

// ingestReads 吸收一条既有「已读文件」消息（跨压缩累积）。
//
// 与 ingest 同理（评审 D-21）：块里的路径只登记「读过」，不再累加次数——旧实现用 touchRead
// （每次 +1），于是读取计数随压缩次数单调上涨。它没被渲染出来所以从没被发现，
// 但同一份证据记两遍这个错误本身不该只在一处修。块里独有的路径插到清单最前（它们更早）。
func (l *workLedger) ingestReads(content string) {
	var blockOnly []string
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "- ") {
			continue
		}
		p := normalizeLedgerPath(strings.TrimPrefix(line, "- "))
		if p == "" {
			continue
		}
		if _, ok := l.readItems[p]; ok {
			continue
		}
		l.readItems[p] = 1
		blockOnly = append(blockOnly, p)
	}
	if len(blockOnly) > 0 {
		l.readOrder = append(append([]string{}, blockOnly...), l.readOrder...)
	}
}

// ledgerPathFromToolResult 从写工具结果文本里解析目标路径（如「已创建 solar-system.html，共 858 行」）。
// 解析失败返回空串（不误记）。
func ledgerPathFromToolResult(content string) string {
	c := strings.TrimSpace(content)
	for _, pre := range []string{"已创建 ", "已覆盖写入 ", "已写入 ", "已更新 ", "已修改 ", "文件 "} {
		if !strings.HasPrefix(c, pre) {
			continue
		}
		rest := strings.TrimPrefix(c, pre)
		if i := strings.IndexFunc(rest, isPathDelim); i > 0 {
			rest = rest[:i]
		}
		if rest = strings.TrimSpace(rest); rest != "" {
			return rest
		}
	}
	return ""
}

// isPathDelim 路径在结果文本里的分隔符（中文逗号/英文逗号/空白/括号/冒号等）。
func isPathDelim(r rune) bool {
	switch r {
	case '，', ',', ' ', '\n', '\r', '\t', '(', '（', '：', ':':
		return true
	}
	return false
}

// ledgerPathFromArgs 从工具调用参数 JSON 里解析目标路径（兼容多种参数名）。
func ledgerPathFromArgs(argJSON string) string {
	if strings.TrimSpace(argJSON) == "" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(argJSON), &m); err != nil {
		return ""
	}
	for _, k := range ledgerPathKeys {
		if v, ok := m[k].(string); ok {
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		}
	}
	return ""
}

// ledgerPathFromCommand 从 run_terminal_cmd 的 command 参数里确定性抽取「被写入/删除/移动」的目标路径。
// 返回 (path, destructive)，path 为空表示未识别到副作用（读命令不记账）。
//
// ⚠️ 红线（P0-3）：必须是**确定性字符串匹配**，绝不引入 LLM 判定——台账的全部价值就在于
// 「不靠模型碰运气」。宁可漏记（读命令不记账，无害）也不要误记（污染台账会误导模型）。
//
// ⚠️ 与既有 normalizeMkdir（internal/tool/impl/terminal_tools.go）保持职责分离：
// 那是**执行期拦截**，这是**记录期抽取**，两者不得混用同一套判定。
func ledgerPathFromCommand(cmd string) (path string, destructive bool) {
	c := strings.TrimSpace(cmd)
	if c == "" {
		return "", false
	}
	// 只取最后一段（管道 / && / ; 之后）：写动作通常在尾部，前面多为生成内容的读命令
	// （如 `cat a.html | head -5`，写动作只在尾部或者根本没有）。
	for _, sep := range []string{"|", "&&", ";"} {
		if i := strings.LastIndex(c, sep); i >= 0 {
			c = strings.TrimSpace(c[i+len(sep):])
		}
	}
	if c == "" {
		return "", false
	}
	// 1) 重定向写（cat > / echo >> / tee 等）：取重定向符之后第一个 token。
	//    必须先判 ">>" 再判 ">"，否则 ">>" 会被单个 ">" 误切成 "> xxx"。
	for _, redir := range []string{">>", ">"} {
		if i := indexRedirOutsideQuotes(c, redir); i >= 0 {
			if p := firstPathToken(c[i+len(redir):]); p != "" {
				return p, false
			}
		}
	}
	// 2) 明确动词：跳过前导开关（-r/-f/-p 等）后取第一个非开关 token。
	fields := strings.Fields(c)
	if len(fields) == 0 {
		return "", false
	}
	switch fields[0] {
	case "rm", "rmdir", "unlink", "del":
		// 破坏性：目标会消失，模型不应再尝试读取/删除它
		if p := firstNonFlagToken(fields[1:]); p != "" {
			return p, true
		}
	case "mv", "cp", "touch", "mkdir", "tee", "install":
		// mv 记源路径并标 destructive（源确实消失了）；cp/touch/mkdir 记目标
		if p := firstNonFlagToken(fields[1:]); p != "" {
			return p, fields[0] == "mv"
		}
	case "sed":
		// sed -i 's/a/b/' file —— 就地修改，目标是最后一个 token
		if last := fields[len(fields)-1]; !strings.HasPrefix(last, "-") {
			if p := firstPathToken(last); p != "" {
				return p, false
			}
		}
	}
	return "", false
}

// indexRedirOutsideQuotes 在引号之外查找重定向符，避免 `grep "a>b" f` 之类被误判为写操作。
func indexRedirOutsideQuotes(s, redir string) int {
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '>':
			if inSingle || inDouble {
				continue
			}
			if redir == ">>" {
				if i+1 < len(s) && s[i+1] == '>' {
					return i
				}
				continue
			}
			// 单个 ">"：跳过 ">>" 的前半（">>" 分支已优先处理过）
			if i+1 < len(s) && s[i+1] == '>' {
				continue
			}
			return i
		}
	}
	return -1
}

// firstPathToken 取片段里第一个 token，剥掉引号并截掉 heredoc 标记（<<EOF / <<'EOF'）。
func firstPathToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, "<<"); i >= 0 {
		s = s[:i]
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return trimLedgerQuotes(fields[0])
}

// firstNonFlagToken 取第一个非开关 token（跳过 -r / -f / -p / --force 等）。
func firstNonFlagToken(fields []string) string {
	for _, f := range fields {
		if strings.HasPrefix(f, "-") {
			continue
		}
		return trimLedgerQuotes(f)
	}
	return ""
}

func trimLedgerQuotes(s string) string {
	return strings.TrimSpace(strings.Trim(s, `"'`))
}

// firstLineSnippet 取工具结果首行并截断，作为台账注记。
// 只取首行：注记要渲染进台账的数据行，多行内容会把一条记录拆成几条（与 D-28 同族，这里由取行天然免疫）。
func firstLineSnippet(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return truncateRunes(strings.TrimSpace(s), max)
}

// attachWorkLedger 把确定性「工作台账」注入压缩后的历史，使其跨压缩永存。
// 先移除 out 中已有的台账消息（避免重复），再插入一条合并重建后的台账；无产出则原样返回。
//
// 位置：紧随 [历史摘要] 之后（若有），否则置于最前——确保模型在读到当前轮工具结果前，
// 已先看到「本会话已产出哪些文件」。
func (c *DefaultCompactor) attachWorkLedger(out, src []model.ChatMessage, r *buildmessage.Report) []model.ChatMessage {
	led := buildWorkLedger(src)
	if r != nil {
		r.LedgerFiles = len(led.items)
		r.ReadFiles = len(led.readItems)
		r.LedgerFilesBefore = led.before
		r.RepeatSuspects = len(led.repeat)
	}
	if led.empty() {
		return out
	}
	produced := led.String()
	reads := led.ReadString()
	if produced == "" && reads == "" {
		return out
	}
	// 移除 out 中已有的台账/已读消息（避免每次压缩重复叠加一条）
	filtered := make([]model.ChatMessage, 0, len(out)+2)
	for _, m := range out {
		if m.Role == model.RoleSystem &&
			(strings.HasPrefix(m.Content, ledgerPrefix) || strings.HasPrefix(m.Content, readPrefix)) {
			continue
		}
		filtered = append(filtered, m)
	}
	// 插入点：跳过开头连续的「摘要 / 原始需求」系统块，台账紧随其后。
	// 用循环而非固定 pos=1——[原始需求] 注入后位置会前移，写死会把它挤到台账之后。
	pos := 0
	for pos < len(filtered) && filtered[pos].Role == model.RoleSystem &&
		(strings.HasPrefix(filtered[pos].Content, summaryPrefix) ||
			strings.HasPrefix(filtered[pos].Content, queriesPrefix)) {
		pos++
	}
	res := make([]model.ChatMessage, 0, len(filtered)+2)
	res = append(res, filtered[:pos]...)
	if produced != "" {
		res = append(res, model.SystemMessage(produced))
	}
	if reads != "" {
		res = append(res, model.SystemMessage(reads))
	}
	res = append(res, filtered[pos:]...)
	return res
}

