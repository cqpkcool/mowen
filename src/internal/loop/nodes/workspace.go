// workspace.go：画布节点往这个员工的工作目录里落盘时共用的两手段——取目录、把用户填的文件名收成一名。
//
// 为什么要这一手而不是各节点自己拼：工作目录的「货币」全仓只有一套口径
// （common.ResolveWorkerWorkingDir：留空按员工名派生 ./.mowen/workspace/<拼音>，默认形状按**当时的数据根**重解，
// 与文件工具同一处出处，见 #64）。渲染 / 转换两类节点都要写文件，两处各抄一遍就会漂成第二套目录。
package nodes

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// workerWorkspaceDir 本节点这一次该往哪个目录写文件（绝对路径，目录已建好）。
//
// 三条口径：
//  1. WorkspaceRoot 为空＝本轮没接到数据根（测试桩 / 装配点没递），**报错**而不是拿空串继续
//     ——见 NodeContext.WorkspaceRoot 那条说明；按进程 cwd 解就是 #64 消掉的第二套目录货币。
//  2. Host 为空（节点单测路径）时员工名与工作目录都取零值，解析结果落到数据根下的 workspace，
//     与「这个员工没配工作目录」同一条路，不另开分支。
//  3. MkdirAll 失败也算这一手的失败：目录建不出来时后面每一次 os.WriteFile 都会以更难懂的理由失败。
func workerWorkspaceDir(ctx *NodeContext) (string, error) {
	if ctx == nil || strings.TrimSpace(ctx.WorkspaceRoot) == "" {
		return "", errors.New("没有可用的数据根工作区（WorkspaceRoot 为空），无法确定文件写到哪个目录")
	}
	wd, name := "", ""
	if ctx.Host != nil {
		wd, name = ctx.Host.WorkingDir, ctx.Host.Name
	}
	dir := common.ResolveWorkerWorkingDir(wd, name, ctx.WorkspaceRoot)
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("工作目录解析结果为空（WorkspaceRoot=" + ctx.WorkspaceRoot + "）")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", errors.New("创建工作目录失败：" + dir + "：" + err.Error())
	}
	return dir, nil
}

// safeArtifactRel 把面板里填的相对路径（"{basic.name}/{basic.name}.json" 这种「一层子目录 + 文件名」）
// 收成一段安全的相对路径：逐段过 sanitizeNameSegment，只是**保留一层目录**。
//
// 为什么不能只取最后一段：按姓名分目录那一族的落点就写在名字里（出厂画布的缺省值就是
// `{basic.name}/{basic.name}.json`），只取最后一段会把那层子目录整枚削掉——字面量还在、目录没了，
// 而且没有任何报错。
//
// 只留最后两段（目录 + 文件名）：这一格是用户自由输入的文本，写 "../../x" 想落到工作目录之外
// 是这一层唯一要挡的事。净化是逐段做的，而 sanitizeNameSegment 会把段首尾的点与空格剥光，
// ".." 走到那一步早就是空串，所以这里只判「清成空串就丢掉这一段」，不再比一遍 ".."。
// 清不出任何一段时回落 def（def 通常是不含目录的裸文件名，落回本层）。
func safeArtifactRel(raw, def string) string {
	parts := strings.Split(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"), "/")
	var kept []string
	for _, p := range parts {
		s := sanitizeNameSegment(p)
		if s == "" {
			continue
		}
		kept = append(kept, s)
	}
	if len(kept) == 0 {
		return def
	}
	if len(kept) > 2 {
		kept = kept[len(kept)-2:]
	}
	return strings.Join(kept, "/")
}

// sanitizeNameSegment 单段名字的净化：剔掉路径分隔符与 Windows 保留字符，再清掉首尾的点与空白。
// 这是这一族唯一的净化尺——原来 basename 那一支另抄了一份同样的两手，两处各写一遍就会漂成
// 一边放行、另一边拦下；那条支路随 writeWorkspaceFile 一起退场后，这里只留一份。
func sanitizeNameSegment(raw string) string {
	s := strings.NewReplacer("/", "", "\\", "", ":", "", "*", "", "?", "", "\"", "",
		"<", "", ">", "", "|", "").Replace(raw)
	return strings.Trim(s, ". ")
}

// artifactPathPlaceholderRe 落盘名里那一枚 `{点分路径}`：段名只许 ASCII 字母、数字、下划线，点分层。
// 刻意不收非 ASCII：路径最终要当目录名与文件名用，面板上填的又是自由文本，
// 收窄一枚取值域比在净化那一步替人改字更好解释。
// **注意这一把尺比数据那侧的键名判据（docdata.go 的 docKeyOK）更严**：后者收中文键，
// 于是「模板的栏目叫『姓名』」时占位符压根填不进去——那正是 2026-10-26 把命名交给模型起的原因
// （保留占位符 `{__fileStem__}`），而不是去放宽这一把尺。
//
// 这一型是命名占位的**唯一**尺子：路径逐字就是数据里的键路径，没有任何特判。
// 为什么是占位符而不是多一枚「按姓名输出」的开关：开关要在三处各配一次、三处都要读，
// 少读一处就是「这一格说按姓名、文件却落在本层」；占位符写在**文件名里**，
// 落盘的名字与配置里填的字面量逐字可比对，面板上看得见自己会写到哪儿。
//
// 2026-10-25 用户裁定：旧的单段别名 `{name}`（曾等价于 `{basic.name}`）**整枚摘掉**。
// 存量画布上仍写着 `{name}` 的那些按裁定不迁移：它现在按字面读作「顶层有个键 name」，
// 取不到就沿回落链往下走一级，并在 note 里点名是 `name`（不是静默落成字面文件名）。
// 出厂那三格 2026-10-26 起写的是保留占位符 `{__fileStem__}`（见 artifactFileStemKey）。
var artifactPathPlaceholderRe = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*)\}`)

// namePlaceholderSpanRe 落盘名里任意一对花括号连同它的内容（**不管内容合不合法**）。
// 它只服务一件事：判「这名字有没有扩展名」时先把占位符整枚摘掉再看房点——
// `{basic.name}` 自己就带点，不摘就会把占位符读成后缀（见 model_constraint_config.go 的 withExtension）。
var namePlaceholderSpanRe = regexp.MustCompile(`\{[^{}]*\}`)

// artifactNamePaths 交出这几份落盘名里出现的每一枚占位路径（去重、按出现次序）。
// 一份名字都没有占位符时返回空 ⇒ 这一轮压根不需要从数据里取任何值（泛化后的通用模板就该走这一条）。
func artifactNamePaths(names ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range names {
		for _, m := range artifactPathPlaceholderRe.FindAllStringSubmatch(n, -1) {
			path := m[1]
			if seen[path] {
				continue
			}
			seen[path] = true
			out = append(out, path)
		}
	}
	return out
}

// expandArtifactPaths 把一份落盘名里的每一枚 `{点分路径}` 换成 segs 里那一段净化好的字形。
// 占位符之外的字形一个字节都不动：用户填的是 `{basic.name}-template.html` 就必须是那个名字，
// 悄悄改大小写或补后缀会让「面板上填的」与「盘上落的」对不上。
// segs 里没有的那一枚**原样留着**：走到替换这一步的每一枚路径都已被回落链填上段名，
// 清单里没有的路径只可能是配置与数据对不上时留下的字面量——留原样反倒让人一眼看出是哪一枚。
func expandArtifactPaths(pattern string, segs map[string]string) string {
	return artifactPathPlaceholderRe.ReplaceAllStringFunc(pattern, func(ph string) string {
		path := strings.TrimSuffix(strings.TrimPrefix(ph, "{"), "}")
		if s, ok := segs[path]; ok {
			return s
		}
		return ph
	})
}

// artifactFileStemKey 模型自己为这一次交付起的输出文件名主干（约束节点提示词点名要的那一枚顶层键）。
//
// 2026-10-26 用户裁定：文件名不再由「数据里恰好有一条叫姓名的路径」决定，而是**在整理成稿那一刻
// 由模型按回落链取名**——姓名 → 文档名称 → 上传文档的原文件名 → 据内容起一个。
// 这一枚键是保留键：它不属于任何一份模板，落盘与递下游前由 removeArtifactStemKey 整键摘掉。
const artifactFileStemKey = "__fileStem__"

// artifactStemOf 从校验后的数据里取模型起的那枚主干；没给、给成非文本、或形状歪，一律答空串
// （空串＝这一级回落不生效，链条继续往下走，而不是报错）。
func artifactStemOf(rep render.DocReport) string {
	return rep.StringAt(artifactFileStemKey)
}

// removeArtifactStemKey 把保留键从那份 JSON 字节里整键摘掉，返回新字节。
//
// 为什么必须摘：这份数据要原样落盘、原样喂给模板与 docx/pptx 导出，留着一枚 `__fileStem__`
// 就是在交付物里夹带一条命名用的元数据。解不出对象 / 键本来不在时原样返回——
// 摘不掉不该把一次正常落盘判死，命名那一级自然回落。
func removeArtifactStemKey(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return raw
	}
	m, ok := generic.(map[string]any)
	if !ok {
		return raw
	}
	if _, has := m[artifactFileStemKey]; !has {
		return raw
	}
	delete(m, artifactFileStemKey)
	b, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return b
}

// artifactStemSources 命名回落链上「占位路径之外」的那几级原料。
type artifactStemSources struct {
	// AIStem 模型在约束那一轮起的 `__fileStem__`（渲染节点从 <主干>.name.txt 边车读回）。
	AIStem string
	// Texts 按优先级排好的几段文本，逐段扫第一个文档文件名（上传素材的原名）：
	// 约束节点喂任务原文 + 上游成稿正文。
	Texts []string
	// DataAt 按点分路径在这份数据里取值（render.DocReport.StringAt）。
	DataAt func(path string) string
	// FirstLeaf 兜底：数据里第一个非空文本叶子（含中文键，走整棵树）。
	FirstLeaf func() string
}

// artifactNameSegs 按每一枚占位路径逐个取名，取不到**不判死**，走五级回落链
// （2026-10-26 用户裁定，撤销 2026-10-21 的「取不到姓名判失败」）：
// 模型起的主干 → 占位路径在数据里的值 → 上传文档的原文件名 → 数据里第一个非空文本 → 时间戳兜底。
//
// 回落值一次算定、所有取不到的路径共用：`{basic.name}/{basic.name}.json` 这种名字里目录段与
// 文件主干是同一枚占位符，逐枚各回落一份就会落进两个地方。
// 返回 (段名表, 回落说明, 生效的那一级)；说明只进 note 与账面，绝不进 fatals。
func artifactNameSegs(paths []string, src artifactStemSources) (map[string]string, []render.Issue, string) {
	if len(paths) == 0 {
		return nil, nil, nameSourceNone
	}
	segs := make(map[string]string, len(paths))
	var issues []render.Issue
	for _, p := range paths {
		s, err := artifactNameSegment(src.DataAt(p), p)
		if err == nil {
			segs[p] = s
			continue
		}
		issues = append(issues, render.Issue{Path: p, Msg: err.Error()})
	}
	if len(issues) == 0 {
		// 全部命中占位路径 ⇒ 这一轮不需要回落。但出厂那三格填的是保留键 `{__fileStem__}`，
		// 它在数据里的值**就是**模型起的名——账面写「path」会把人引向「数据里恰好有一条叫这个名字的栏」，
		// 而真正起作用的那一手是模型取名，所以那一格在这种情况下记 nameSourceAI。
		if len(paths) == 1 && paths[0] == artifactFileStemKey {
			return segs, nil, nameSourceAI
		}
		return segs, nil, nameSourcePath
	}
	fb, level := artifactStemFallback(src)
	out := make([]render.Issue, 0, len(issues))
	for _, it := range issues {
		// 保留键那一枚的话要说两遍原因：它在数据里取不到是**设计**（约束节点落盘前整键摘掉），
		// 写成「在这份数据里取不到」会被读成「素材缺那一栏」，而真相是下游只能靠边车对名字。
		why := it.Path + " 在这份数据里取不到"
		if it.Path == artifactFileStemKey {
			why = "保留键 " + it.Path + " 只用于命名（落盘前整键摘掉，所以数据里读不到它）"
		}
		it.Msg = why + "，本轮命名回落：" + fb + "（" + level + "）"
		out = append(out, it)
		segs[it.Path] = fb
	}
	return segs, out, level
}

// 回落链各级在账面与 note 里的名字。
const (
	nameSourceNone   = "none"
	nameSourcePath   = "path"
	nameSourceAI     = "模型取名"
	nameSourceUpload = "上传文档名"
	nameSourceLeaf   = "数据第一个文本"
	nameSourceStamp  = "时间戳兜底"
)

// artifactStemFallback 按优先级算出回落用的那一段名：模型主干 → 上传文档名 → 第一个文本 → 时间戳。
func artifactStemFallback(src artifactStemSources) (string, string) {
	for _, pair := range []struct{ raw, level string }{
		{src.AIStem, nameSourceAI},
		{artifactUploadName(src.Texts), nameSourceUpload},
	} {
		if s, err := artifactNameSegment(pair.raw, ""); err == nil {
			return s, pair.level
		}
	}
	if src.FirstLeaf != nil {
		if s, err := artifactNameSegment(src.FirstLeaf(), ""); err == nil {
			return s, nameSourceLeaf
		}
	}
	return "未命名-" + time.Now().Format("20060102-150405"), nameSourceStamp
}

// uploadDocNameRe 一段文本里第一个「文档文件名」的形状：后缀逐字点名，名字部分只吃「紧挨着扩展名」那一截。
//
// 名字里**不许出现空白**（RE2 没有后查，判不了「这个空格前面是不是还有散文」）：
// 「请按 床带数据推入-终稿.docx 整理」这一句里，一旦允许空格，最左匹配会从「请按」起一路吃到后缀，
// 于是段名变成 `请按 床带数据推入-终稿`——把任务原文的动词抄进了目录名。
// 代价是带空格的英文名（`my resume.docx`）只认后缀前最后那一段（`resume`）；
// 这一级本就是「模型没起名」时的兜底，宁可短也别脏，且空格在文件名里会连着引号一起出问题。
var uploadDocNameRe = regexp.MustCompile(`([\p{L}\p{N}][\p{L}\p{N}._()\-]*\.(?:docx?|pdf|xlsx?|pptx?|md|txt|json))`)

// artifactUploadName 从几段文本里扫第一个文档文件名，去掉扩展名后当段名（回落链第三级）。
//
// 为什么从文本里扫而不是读工作目录：上传的素材以文件名的形式写在任务原文与成稿正文里，
// 而扫目录会把上一轮的交付、别人的交付一起扫进来——那才是真的取错名字。
func artifactUploadName(texts []string) string {
	for _, t := range texts {
		if m := uploadDocNameRe.FindStringSubmatch(t); m != nil {
			return strings.TrimSuffix(m[1], filepath.Ext(m[1]))
		}
	}
	return ""
}

// segsInPathOrder 把段名表按占位路径出现的次序拼成 `路径=段名` 清单，给账面用。
// 直接拼 map 会让同一轮两次跑出不同的字序（Go 的 map 遍历是随机的），而账面的用处就是让人
// 一眼看出「这一轮落到哪个目录去了」——次序不定死等于没记。
func segsInPathOrder(paths []string, segs map[string]string) []string {
	var out []string
	for _, p := range paths {
		if s, ok := segs[p]; ok {
			out = append(out, "{"+p+"}="+s)
		}
	}
	return out
}

// placeholderNames 模型爱编的「占位字」清单：素材里没有那一栏的值时，模型不说没有，
// 而是写「待填写」「TODO」这类字面占位来交差（2026-10-22 真机：约束节点先交
// "待填写"、重问一轮又交 "待填写姓名"，两个文件夹就这么落了盘）。
// 这些值非空，旧的「空值才判死」拦不住它们——必须逐字点名。
// 泛化之后这一张表管的是**任何**被拿来命名的那一栏，不只姓名。
// 清单保持保守：只收「一眼就是占位」的字形，宁可漏一个也别错杀真名（真有人叫「待定」吗？没有就对了）。
var placeholderNames = map[string]bool{
	"待填写": true, "待填": true, "待填写姓名": true, "填写姓名": true, "姓名": true,
	"未填写": true, "待补充": true, "待定": true, "无": true, "未知": true,
	"name": true, "unknown": true, "n/a": true, "tbd": true, "todo": true, "xxx": true,
}

// isPlaceholderName 这个姓名是不是占位字（大小写不敏感、先去首尾空白）。
func isPlaceholderName(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return placeholderNames[s]
}

// artifactNameSegment 把数据里取来的那一段值收成能当目录名与文件名主干的安全字形；取不到就报错。
//
// 2026-10-26 用户裁定：这一手报错**不再是判死的入口**，而是回落链上「这一级取不到」的问路——
// artifactNameSegs 收到这个 error 就往下一级走（模型主干 → 上传文档名 → 第一个文本 → 时间戳）。
// 报错本身的两条判据照旧成立：空值当段名会让两份交付叠在同一个文件名上静默互相覆盖；
// 「待填写」这类占位字不是名字，是模型在素材缺那一栏时编出来交差的字面量，
// 放行就是给盘上添一个谁也对不上号的目录（2026-10-22 用户裁定，回落链上每一级都过这把尺）。
// path 只用来把说明指回面板上填的那一枚占位符（{basic.name} 取不到 vs {company} 取不到是两件事）；
// 回落链上那些不来自某一枚路径的段名传空串。
func artifactNameSegment(raw, path string) (string, error) {
	s := strings.Join(strings.Fields(strings.NewReplacer("/", " ", "\\", " ", ":", " ", "*", " ", "?",
		" ", "\"", " ", "<", " ", ">", " ", "|", " ", "\t", " ").Replace(raw)), " ")
	s = strings.Trim(s, ". ")
	if s == "" {
		return "", errors.New("落盘名里的 {" + path + "} 在这份数据里取不到值（" + path +
			" 为空或只剩非法字符），无法按它建目录与命名：请先补上这一栏再交付")
	}
	if isPlaceholderName(s) {
		return "", errors.New(path + " 是「" + s + "」这类占位字而不是真实名字，无法按它命名：素材里没有就如实判负，不要编造占位名")
	}
	return s, nil
}

// baseOfName 文件名去掉最后一个扩展名（"resume.html" → "resume"）。
// 转换节点用它把上游那份 html 的主干当成输出主干，用户只填一处名字就够。
func baseOfName(name string) string {
	return strings.TrimSuffix(name, filepath.Ext(name))
}

// isHTMLName 这个文件名（或路径）是不是 .html / .htm（大小写都认）。
// 渲染节点挑模板、转换节点挑网页简历，用的是同一把尺子，不在两处各写一遍后缀判据。
func isHTMLName(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".html", ".htm":
		return true
	}
	return false
}

// lastHTMLArtifact 从产物清单里挑**最后一条** HTML 路径（绝对），没有则空串。
//
// 清单是追加序，所以「最后一条」＝最近一次上游产出的那份页面，语义与逐节点往下传的内容通道一致。
// exclude 传本节点自己的输出绝对路径：渲染节点自环重跑时，清单里既有一轮前的成品、也有上游的模板，
// 不排掉自己那份就会拿「渲染出来的页面」当模板再渲染一遍——看着仍成功，内容却逐轮套娃。
func lastHTMLArtifact(ctx *NodeContext, exclude string) string {
	if ctx == nil {
		return ""
	}
	pick := ""
	for _, p := range ctx.ArtifactsVal() {
		if p == "" || !isHTMLName(p) {
			continue
		}
		if exclude != "" && filepath.Clean(p) == filepath.Clean(exclude) {
			continue
		}
		pick = p
	}
	return pick
}

// lastJSONArtifact 从产物清单里挑最后一条 .json 路径（绝对），没有则空串。
// 转换节点的 Word/PPT 两路要的是数据而不是页面，内容通道被上游改写时这一格是它的退路。
func lastJSONArtifact(ctx *NodeContext) string {
	if ctx == nil {
		return ""
	}
	pick := ""
	for _, p := range ctx.ArtifactsVal() {
		if p == "" {
			continue
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".json":
			pick = p
		}
	}
	return pick
}

// writeWorkspaceFileRel 把字节写到 dir 下的 rel（**可含一层子目录**），返回绝对路径。
//
// 名字先过 safeArtifactRel 防目录逃逸；那一层子目录要自己建——按姓名分目录之后，工作目录之下会
// 多出一层以姓名命名的目录（<工作目录>/张三/张三.html），而 os.WriteFile 不会替人建它，
// 不建的话每一次落盘都以 "no such file or directory" 失败，而报错里看不出是目录没建。
// 写完按盘上事实回执：os.WriteFile 返回 nil 不等于文件真的能读回来
// （转换节点随后就把这条路径当打印输入交给 Chrome）。
func writeWorkspaceFileRel(dir, rel string, data []byte) (string, error) {
	clean := safeArtifactRel(rel, "out")
	abs := filepath.Join(dir, filepath.FromSlash(clean))
	if sub := filepath.Dir(abs); sub != dir {
		if err := os.MkdirAll(sub, 0o755); err != nil {
			return "", errors.New("创建输出目录失败：" + sub + "：" + err.Error())
		}
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		return "", errors.New("写入 " + abs + " 失败：" + err.Error())
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", errors.New("写完即不可读：" + abs + "：" + err.Error())
	}
	if fi.Size() == 0 {
		return "", errors.New("写入 " + abs + " 后是 0 字节")
	}
	return abs, nil
}

// recordArtifact 把一条落盘路径同时记进两格：产物清单（供下游定位被测对象 / 打印输入）
// 与「本轮产出过文件」那个闸门位（e2e 节点据此判断有没有可测产物，见 NodeContext.ArtifactsProduced）。
// 只追加清单不置闸门 = 下游 e2e 仍按「无产物」跳过，那是半个接线。
func recordArtifact(ctx *NodeContext, path string) {
	if ctx == nil || path == "" {
		return
	}
	ctx.AppendArtifact(path)
	ctx.MarkArtifactProduced()
}

// nameSidecarSuffix 命名边车的后缀：<主干>.name.txt 里那一行字就是这一次交付定下的输出文件名主干。
//
// 为什么要一枚边车文件而不是把主干塞进数据 JSON：那份数据是交付物，会原样进 docx/pptx 导出，
// 留一枚 `__fileStem__` 就是在交付物里夹带元数据；而下游「渲染并导出」必须与约束节点落在
// **同一个目录**（口径：同目录同主干），跨节点唯一共享的实物就是盘上的产物清单。
const nameSidecarSuffix = ".name.txt"

// writeNameSidecar 在数据文件旁边落一枚命名边车（内容是模型起的主干），并把路径记进产物清单。
// 与数据、模板同批落盘，下游据此把自己的 htmlName 也解到同一层目录里。
func writeNameSidecar(ctx *NodeContext, dataAbs, stem string) error {
	abs, err := writeWorkspaceFileRel(filepath.Dir(dataAbs), stem+nameSidecarSuffix, []byte(stem))
	if err != nil {
		return err
	}
	recordArtifact(ctx, abs)
	return nil
}

// lastNameSidecarStem 从产物清单**从后往前**找最近一枚 .name.txt，读出那一行主干。
//
// 取最后而不是第一枚：清单是追加序，最后一枚属于本轮的约束节点；回炉重跑时上一轮的旧边车
// 还在清单里，按第一枚读会拿上一轮的名字。读不到/空文件一律答空串——下游的回落链自然往下走一级。
func lastNameSidecarStem(paths []string) string {
	for i := len(paths) - 1; i >= 0; i-- {
		p := paths[i]
		if !strings.HasSuffix(p, nameSidecarSuffix) {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if s := strings.TrimSpace(string(b)); s != "" {
			return s
		}
	}
	return ""
}
