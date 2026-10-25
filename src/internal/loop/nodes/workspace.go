// workspace.go：画布节点往这个员工的工作目录里落盘时共用的两手段——取目录、把用户填的文件名收成一名。
//
// 为什么要这一手而不是各节点自己拼：工作目录的「货币」全仓只有一套口径
// （common.ResolveWorkerWorkingDir：留空按员工名派生 ./.mowen/workspace/<拼音>，默认形状按**当时的数据根**重解，
// 与文件工具同一处出处，见 #64）。渲染 / 转换两类节点都要写文件，两处各抄一遍就会漂成第二套目录。
package nodes

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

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

// artifactPathPlaceholderRe 落盘名里那一枚 `{点分路径}`：段名只许字母、数字、下划线，点分层。
// 刻意不收非 ASCII：路径最终要当目录名与文件名用，而这一格填的是**数据里的键名**，
// 闸门那侧的键名判据（docdata.go 的 docKeyRe）也只收 ASCII——两边同一把尺，别一边认一边不认。
//
// 这一型是命名占位的**唯一**尺子：路径逐字就是数据里的键路径，没有任何特判。
// 为什么是占位符而不是多一枚「按姓名输出」的开关：开关要在三处各配一次、三处都要读，
// 少读一处就是「这一格说按姓名、文件却落在本层」；占位符写在**文件名里**，
// 落盘的名字与配置里填的字面量逐字可比对，面板上看得见自己会写到哪儿。
//
// 2026-10-25 用户裁定：旧的单段别名 `{name}`（曾等价于 `{basic.name}`）**整枚摘掉**，
// 出厂画布那三格已同步换成 `{basic.name}`。存量画布上仍写着 `{name}` 的那些按裁定不迁移：
// 它现在按字面读作「顶层有个键 name」，取不到就在判定里点名 `name`（不是静默落成字面文件名）。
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
// segs 里没有的那一枚**原样留着**：能走到落盘这一步说明取值那一手已经全绿，
// 在这里静默换成空串只会得到一个叫 `{basic.name}.json` 的文件而没人报死。
func expandArtifactPaths(pattern string, segs map[string]string) string {
	return artifactPathPlaceholderRe.ReplaceAllStringFunc(pattern, func(ph string) string {
		path := strings.TrimSuffix(strings.TrimPrefix(ph, "{"), "}")
		if s, ok := segs[path]; ok {
			return s
		}
		return ph
	})
}

// artifactNameSegs 按每一枚占位路径逐个取值、收成能当目录名与文件名主干的字形。
//
// 返回 (段名表, 一份条项清单)，清单里每一条都带着自己那条路径：调用方把它们原样并进 fatals，
// 于是「模型还有一次改口的机会」而不是第一枚取不到就把其余几枚的毛病一起吞掉。
// at 是「这条路径在这份数据里值多少」——约束节点交给 DocReport.StringAt，
// 渲染节点在换尺之前只能交出 basic.name 那一条（批次 4 一起换掉）。
func artifactNameSegs(paths []string, at func(path string) string) (map[string]string, []render.Issue) {
	if len(paths) == 0 {
		return nil, nil
	}
	segs := make(map[string]string, len(paths))
	var issues []render.Issue
	for _, p := range paths {
		s, err := artifactNameSegment(at(p), p)
		if err != nil {
			issues = append(issues, render.Issue{Path: p, Msg: err.Error()})
			continue
		}
		segs[p] = s
	}
	return segs, issues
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
// 为什么取不到要**判失败**而不是回落一个通用名（2026-10-21 用户裁定，泛化之后理由不变）：
// 按这一栏分目录这件事天然要求「这一份交付是谁的」有确定答案。值为空时回落成通用名，
// 两份不同人的交付就会叠在同一个文件名上——后一份静默覆盖前一份，而回执上每一步都是成功。
// 判死并点名缺的是哪条路径反而便宜：约束节点会带着它重问一次模型。
// 「待填写」这类占位字同样判死（2026-10-22 用户裁定：不许输出占位文件夹）：它们不是名字，
// 是模型在素材缺这一栏时编出来交差的字面量，放行就是给盘上添一个谁也对不上号的目录。
// path 只用来把报错指回面板上填的那一枚占位符（{basic.name} 取不到 vs {company} 取不到是两件事）。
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
