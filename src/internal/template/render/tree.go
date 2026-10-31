package render

// tree.go：模板库的**树形结构**（目录 + 模板）与目录、模板的增删与移动。
//
// 面板那一栏是一棵文件树：建目录、把模板导进某个目录、在树上移动一份模板，目录可任意层嵌套。
// 四条承重口径：
//
//  1. **id 就是相对库根的路径**（`a/b/我的模板`），不带扩展名。它要进 workConfig.theme，
//     所以一个 id 必须能唯一确定一份模板——目录名参与这个唯一性，重名只在同一目录内才算冲突。
//     安全净化见 safeUserTemplateID：**逐段**校验，而不是整串剥字符（整串剥会把
//     `a/../../etc/passwd` 洗成 `aetcpasswd` 这种看似合法、实则不再是他要的那个名字的东西）。
//  2. **盘上是唯一原件，列举这一趟不许有写**：2026-10-24 出厂那 9 份落进 <数据根>/template/内置/ 之后，
//     树上没有一行是盘外之物。旧状是它们住在 go:embed 里、盘上无处安放，只能另记一份 .layout.json
//     台账说「这一枚被收进了哪个目录」——台账与盘上不一致时（手删了目录、台账还记着），
//     用户看到的是一棵对不上的树。台账、虚拟的「内置」组、System 标记这三件一起退场。
//     「内置」现在是盘上那枚**真目录**：能进能退，右键那几条（删除 / 在里面建目录 / 把选中的移进来）
//     都真的执行得动；删了它下次启动会按出厂字节把那一层的 9 份补回来（与出厂件不可删同一口径，会说破）。
//  3. **删目录连内容一起删**（用户选定）：模板的 `<id>.html` 与 `<id>.json` 是同生共死的一对，
//     递归时两者一起走；只删 .html 留下 .json 孤儿，下次同名传进来就会带上上一份的数据。
//  4. **出厂那 9 枚住在 内置/ 那一层、那一层钉在树顶**：内容改得、位置动不得（删除与移动都拒，
//     分别见 DeleteUserTemplate 与 MoveTemplate）。两条理由都落在「没有回执的静默失败」那一档：
//     那一层那一份是 ReleaseBuiltinTemplates 的落点，移走它下次启动会照出厂字节在同一处再补一份，
//     树里凭空多出两枚同名版式；而 classic 是「选中的模板读不到」那一路回落要读的缺省主题
//     （见 nodes.resolveResumeTemplate），移走它等于把那条回落一起拆了。
//     ⚠ 一棵树上有**两枚坐标**，各读各的（这是 2026-10-24 真搬家之后新长出来的分家，改这一族前先读懂）：
//     Path 是**盘上真实相对路径**（`内置/classic`），ID 是**规范 id**（`classic`，即 workConfig.theme
//     里存的那一枚）。存量画布里存的是裸名，面板拿 ID 与它比对——若只发一条 Path 且它带前缀，
//     每一台升级过的机器都会看到「存的模板已不在模板库里（多半被删了）」，而那份模板就在眼前那一行；
//     若只发裸 id（这一版先前就是这么写的），前端按前缀算的「这一层下有几份模板」会数出 **0**，
//     于是删「内置」那一层的确认句说「它下面没有模板」，点下去却真删掉 9 份——没有回执的谎。
//     两条各留一条：前缀算术只认 Path，身份与 theme 只认 ID。落点由 templateRel 一处承担。
import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// tplNodeDir / tplNodeTpl 树节点的两种类型（给前端的 type 字段）。
const (
	tplNodeDir = "dir"
	tplNodeTpl = "tpl"
)

// maxTplDepth 目录最深几层。
// 不严卡会让一次「手滑建了一百层」把列举拖成一次深递归；而真用到的树不会超过十层。
const maxTplDepth = 10

// TplNode 模板库树上的一个节点。
type TplNode struct {
	// Type：tplNodeDir 或 tplNodeTpl。
	Type string
	// Name 显示名（路径的末段）。
	Name string
	// Path 相对库根的**真实盘上路径**：目录就是目录路径，模板就是它去扩展名的位置（出厂那 9 枚是
	// `内置/classic`）。前端按前缀算「这一层下有几份」「选中那份是否已在目标层里」只认这一枚。
	Path string
	// ID 这一份模板的**规范 id**＝写进 workConfig.theme 的那一枚：出厂件是裸名（`classic`，与存量
	// 画布里存的逐字相同，见文件头口径 4），其余与 Path 相同。目录恒为空串（目录没有 id）。
	ID string
	// Builtin 这一枚是不是出厂那一族：模板＝`内置/` 那一层里命中出厂名单的那 9 枚，
	// 目录＝库根的「内置」那一层本身（判据是名字，不看它下面还有没有出厂件）。
	// 判据一律看盘上那一条路径，不记盘外的账（口径 2）。
	Builtin bool
	// HasData 有没有配套数据（仅模板；出厂那几枚通常没有，除非有人给它配过 .json）。
	HasData bool
	// HasSchema 有没有落盘的数据规则（<id>.schema.json）：新上传的模板恒有，出厂那几枚
	// 要等人在「数据规则」那一页存过一次才有。
	HasSchema bool
	// Children 子节点（仅目录；列举时目录在前、模板在后，各按名字排）。
	Children []TplNode
}

// ─────────────────────────────────────────────────────────── 路径净化

// safeUserTemplateID 把任意输入净化成一个安全的模板 id（可含 `/` 分隔的目录）。
//
// 与旧版（只认单段文件名）的差别就在这一段：现在 `/` 是**分隔符**而不是非法字符。
// 逐段净化的理由写在文件头第 1 条——整串剥字符会把穿越路径洗成一个合法但走样的名字。
//
// 仍然保留的旧口径：末段剥 `.html` / `.htm`（落盘路径统一补 .html，id 带扩展名会叠成
// `x.html.html`，与列举时的 TrimSuffix 对不上账）。
func safeUserTemplateID(raw string) string {
	s := strings.TrimSpace(raw)
	// 反斜杠也当分隔符：Windows 上有人会粘 `目录\模板`，而当成分隔符比当非法字符更符合他的意思。
	s = strings.ReplaceAll(s, "\\", "/")
	// 绝对路径一律按相对处理（前导斜杠去掉）：模板 id 只能是库内的相对路径。
	s = strings.TrimPrefix(s, "/")

	segs := strings.Split(s, "/")
	kept := make([]string, 0, len(segs))
	for i, seg := range segs {
		seg = cleanTplSegment(seg)
		if seg == "" {
			continue // 空段（连续斜杠、纯空白、纯点）直接丢，不进路径
		}
		// 末段才剥扩展名：中间那些段是目录名，把 `a.html/b` 的 .html 剥掉是改了他要的目录名。
		if i == len(segs)-1 {
			seg = trimTplExt(seg)
			if seg == "" {
				continue
			}
		}
		kept = append(kept, seg)
	}
	if len(kept) == 0 {
		return fmt.Sprintf("tpl-%d", os.Getpid())
	}
	if len(kept) > maxTplDepth {
		kept = kept[:maxTplDepth]
	}
	return strings.Join(kept, "/")
}

// validTplID 一条 id 是不是库内合法的相对路径（**只判不改**）。
//
// 为什么要这一条而不再靠「拼完路径再看落没落在库内」：那条判据只能挡住**逃出去**的，
// 挡不住 `/abs/evil` 这种——Join 会把它并进库内（`库/abs/evil`），落点检查看着合法，
// 于是写就写进去了。旧状是靠「中间目录不存在 ⇒ WriteFile 失败」意外挡住的，
// 而模板库改成树之后中间目录是**要建**的，那道意外防线没了，必须换成显式判据。
//
// 与 safeUserTemplateID 的分工：那个是「净化」（把任意输入收成一个能用的 id），
// 这个是「校验」（存/读/删时确认拿到的 id 没被人塞进不该有的东西）。
func validTplID(id string) error {
	s := strings.TrimSpace(id)
	if s == "" {
		return errors.New("模板 id 为空")
	}
	s = strings.ReplaceAll(s, "\\", "/")
	if strings.HasPrefix(s, "/") {
		return errors.New("模板 id 不能是绝对路径：" + id)
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" {
			return errors.New("模板 id 含空段：" + id)
		}
		if seg == "." || seg == ".." {
			return errors.New("模板 id 含穿越段：" + id)
		}
		if cleanTplSegment(seg) != seg {
			return errors.New("模板 id 段名不合法：" + seg)
		}
	}
	return nil
}

// cleanTplSegment 净化路径的一段：剔非法字符与控制字符、清首尾的点与空格；
// `.` / `..` 与 Windows 保留名返回空串（由调用方丢弃该段）。
func cleanTplSegment(seg string) string {
	s := strings.TrimSpace(seg)
	// 先判穿越：这一段留着就是「..」，净化后是空，但空段与「这一段被扔了」是两件事，
	// 这里显式判掉，免得 `a/../b` 静默变成 `a/b`（看起来成功，落点却是另一处）。
	if s == "." || s == ".." {
		return ""
	}
	s = unsafeIDChars.ReplaceAllString(s, "")
	s = strings.Trim(s, ". ")
	if s == "" {
		return ""
	}
	if isWindowsReservedName(s) {
		return ""
	}
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}

// windowsReserved 段名撞上这些（Windows 设备名）会被系统当成设备而不是文件：
// 建出来的「目录」打不开也删不掉，而报错信息完全指不到这一层。
var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// isWindowsReservedName 段名是否是 Windows 保留设备名（大小写不敏感，带扩展名的 `CON.html` 也算）。
func isWindowsReservedName(seg string) bool {
	upper := strings.ToUpper(seg)
	if i := strings.Index(upper, "."); i >= 0 {
		upper = upper[:i]
	}
	return windowsReserved[upper]
}

// trimTplExt 去掉末段的 .html / .htm（大小写都认）。
func trimTplExt(s string) string {
	lower := strings.ToLower(s)
	for _, ext := range []string{".html", ".htm"} {
		if strings.HasSuffix(lower, ext) {
			return s[:len(s)-len(ext)]
		}
	}
	return s
}

// ─────────────────────────────────────────────────────────── 列举

// ListTemplateTree 列模板库成一棵树：结构与盘上一致，「内置」那一层钉在树顶。
//
// 与 ListTemplates（平表）的区别不只是形状：平表只认根层，树把 id 当路径，子目录里那几份也列得出来。
// baseDir 为空（没接数据根）时列不出任何一行——旧状里那 9 枚住在二进制内、没有数据根也照样列得出，
// 现在它们是盘上的文件，数据根就是它们的家（见文件头口径 2）。
func ListTemplateTree(baseDir string) []TplNode {
	if strings.TrimSpace(baseDir) == "" {
		return nil
	}
	roots := readDirNodes(baseDir, libraryDir(baseDir), "", 0)
	pinBuiltinsFirst(roots)
	return roots
}

// pinBuiltinsFirst 把出厂那一层钉在库根最前（以及兜底：万一还有出厂枚直接躺在根层，也钉住）。
// sortNodes 按名字排，而中文目录名之间排不出用户心里那条序（今天在第一行、建一个叫「甲」的目录就掉到后面）；
// 出厂那几枚是常驻的一组，钉住它们树顶才永远在同一处——这是旧「内置」虚拟组唯一留下的形状，
// 只是那一组现在是真目录，不再由列举凭空造一行出来。
func pinBuiltinsFirst(ns []TplNode) {
	head := make([]TplNode, 0, len(ns))
	tail := make([]TplNode, 0, len(ns))
	for _, n := range ns {
		if n.Builtin {
			head = append(head, n)
			continue
		}
		tail = append(tail, n)
	}
	// 就地改内容：调用方手里是同一片切片，返回新切片反而让上游看不到这一趟。
	merged := append(head, tail...)
	copy(ns, merged)
}

// readDirNodes 递归读一层目录，返回它的子节点（目录在前、模板在后由 sortNodes 统一排）。
// baseDir 是**数据根**（HasUserData / templatePath 要的那一层），absDir 是本层绝对路径，
// rel 为本层相对库根的路径（根层为空串）。
//
// ⚠ baseDir 与 absDir 差两级（<root> 与 <root>/template），递归里最容易顺手把
//
//	absDir 当数据根递给 HasUserData——那样配套数据会被按 <库>/<库>/a/b.json 去找，恒为「没有」。
func readDirNodes(baseDir, absDir, rel string, depth int) []TplNode {
	if depth > maxTplDepth {
		return nil
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return nil
	}
	out := make([]TplNode, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		// 点开头的一律跳过：编辑器与系统留下的 .DS_Store 之类都不是模板（旧台账 .layout.json 也在这条里）。
		if strings.HasPrefix(name, ".") {
			continue
		}
		childRel := name
		if rel != "" {
			childRel = rel + "/" + name
		}
		if e.IsDir() {
			out = append(out, TplNode{
				Type: tplNodeDir,
				Name: name,
				Path: childRel,
				// 「内置」那一层自己也带身份：它不是用户建出来的目录，而是出厂那 9 枚的居所，
				// 列举把它当一枚真目录列（能进、能列子里），同时靠这一格让 pinBuiltinsFirst 把它钉在树顶。
				// 判据是**库根那一层的名字**，不是「它下面有没有出厂件」——用户把里面清空之后它还是那一层。
				Builtin:  rel == "" && name == BuiltinDirName,
				Children: readDirNodes(baseDir, filepath.Join(absDir, name), childRel, depth+1),
			})
			continue
		}
		// 模板那一行的 Path 是它的 **id**＝相对库根、去扩展名的那一条路径
		// （TemplateBytes / HasUserData / DeleteUserTemplate 吃的都是这一枚，带上 .html 就读不到自己列出来的行）。
		id := tplIDOf(name)
		if id == "" {
			continue // 配套数据 .json 与杂物不算一行（与 userdata.go 文件头口径 2 同一把尺）
		}
		tplRel := id
		if rel != "" {
			tplRel = rel + "/" + id
		}
		// 出厂身份只看 **内置/ 那一层**（口径 4）：别的层里一份叫 classic.html 的是用户自己的东西，
		// 不该享受「出厂名」「不可删不可移」那两件事，也不该被 ReleaseBuiltinTemplates 当成出厂件。
		builtin := rel == BuiltinDirName && IsBuiltin(id)
		display := id
		// 出厂那一行：显示名走内置表里的中文名，ID 交**裸 id**（classic），Path 仍留盘上那条
		// （内置/classic）。两枚坐标各自承担哪一件事、为什么不能只发一枚，见文件头口径 4 那段 ⚠。
		if builtin {
			display = BuiltinName(id)
		}
		nodeID := tplRel
		if builtin {
			nodeID = id
		}
		out = append(out, TplNode{
			Type:      tplNodeTpl,
			Name:      display,
			ID:        nodeID,
			Path:      tplRel,
			Builtin:   builtin,
			HasData:   HasUserData(baseDir, nodeID),
			HasSchema: HasUserSchema(baseDir, nodeID),
		})
	}
	sortNodes(out)
	return out
}

// sortNodes 目录在前、模板在后，各自按名字排：界面上一棵树若目录与模板混排，
// 「我要的那个目录在哪」就得靠扫全文，而目录本来就是少数、且是找东西的入口。
func sortNodes(ns []TplNode) {
	sort.SliceStable(ns, func(i, j int) bool {
		if (ns[i].Type == tplNodeDir) != (ns[j].Type == tplNodeDir) {
			return ns[i].Type == tplNodeDir
		}
		return ns[i].Name < ns[j].Name
	})
	for i := range ns {
		if len(ns[i].Children) > 0 {
			sortNodes(ns[i].Children)
		}
	}
}

// ─────────────────────────────────────────────────────────── 目录增删

// CreateTemplateDir 建一个目录（可一次建出多级），返回净化后的相对路径。
//
// 存在的目录不算错：用户在树上「新建目录」时手滑建了个同名的，报红不如告诉他建好了。
// 名字仍走 safeUserTemplateID 那一套逐段净化（建目录与存模板是同一枚 id 空间的两件事，
// 两把尺会让 `a/b` 这个目录与 `a/b` 这份模板指到同一处）。
func CreateTemplateDir(baseDir, rawPath string) (string, error) {
	if baseDir == "" {
		return "", errors.New("没有可用的数据根目录，无法创建模板目录")
	}
	// 防穿越：目录名里出现 `..` 段或绝对路径时，safeUserTemplateID 会把它们静默洗成另一个合法名字
	// （`a/../../etc` → `a/etc`、`../x` → `x`），用户看到的是「建好了、但不在我想要的地方」，
	// 比直接报红更难查。这里显式拒掉，前端在 confirm 之前就能拿到红字。与 DeleteTemplateDir
	// 用同一把尺（validTplID 也认这两种），两处口径不漂。
	if err := rejectEscapePath(rawPath); err != nil {
		return "", err
	}
	path := safeUserTemplateID(rawPath)
	if path == "" {
		return "", errors.New("目录名为空")
	}
	abs := filepath.Join(libraryDir(baseDir), filepath.FromSlash(path))
	if !insideLibrary(baseDir, abs) {
		return "", errors.New("目录名不合法：" + path)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", fmt.Errorf("创建模板目录失败：%w", err)
	}
	return path, nil
}

// DeleteTemplateDir 删除一个目录（连同其下所有模板、配套数据与子目录）。
//
// 连内容一起删是用户在 2026-10-24 选的口径，所以这一处**不**设「空目录才可删」的闸；
// 代价由调用方那句二次确认承担（面板上弹的是「连同 N 份模板一起删」）。
// 防穿越与删模板同一只手：先净化、再校验落点仍在库内，最后才动盘。
func DeleteTemplateDir(baseDir, rawPath string) (int, error) {
	if baseDir == "" {
		return 0, errors.New("没有可用的数据根目录，无法删除模板目录")
	}
	path := strings.Trim(strings.TrimSpace(rawPath), "/")
	if path == "" {
		return 0, errors.New("不能删除模板库的根目录")
	}
	// 逐段校验（不净化）：删错了名字比建错了严重，静默改写成另一个目录是灾难。
	for _, seg := range strings.Split(path, "/") {
		if seg == "" || seg == "." || seg == ".." || cleanTplSegment(seg) != seg {
			return 0, errors.New("目录名不合法：" + path)
		}
	}
	abs := filepath.Join(libraryDir(baseDir), filepath.FromSlash(path))
	if !insideLibrary(baseDir, abs) {
		return 0, errors.New("目录名不合法：" + path)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return 0, errors.New("目录不存在：" + path)
	}
	if !info.IsDir() {
		return 0, errors.New("那不是一个目录：" + path)
	}
	n := countTplFiles(abs)
	if err := os.RemoveAll(abs); err != nil {
		return 0, fmt.Errorf("删除目录失败：%w", err)
	}
	// 删完若父目录变空，一路向上清掉直到遇着非空或回到库根：否则留下一堆空壳目录，
	// 与「删目录＝连内容一起删」的口径对不上（详见 CreateAndDeleteDir 用例——删 a/b 后 a 也应消失）。
	pruneEmptyDirs(baseDir, filepath.Dir(abs))
	return n, nil
}

// pruneEmptyDirs 从 dir 起向上清理空目录，直到遇着非空目录或回到库根（userTemplateDir）。
// 只删真的空掉的壳：某目录还有其它子目录/模板时停住，不会误删残留内容。
func pruneEmptyDirs(baseDir, dir string) {
	root := libraryDir(baseDir)
	for dir != "" && dir != root && strings.HasPrefix(dir, root) {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) > 0 {
			return
		}
		parent := filepath.Dir(dir)
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = parent
	}
}

// rejectEscapePath 目录名出现 `..` 段或绝对路径时显式报错（不交给 safeUserTemplateID 静默净化）：
// 净化会把穿越段洗成合法但走样的名字，用户要的和落地的不是同一处。空段（连续斜杠）不在此列——
// 它交给净化层丢弃即可，不算穿越。
func rejectEscapePath(raw string) error {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "\\", "/")
	if s == "" {
		return errors.New("目录名为空")
	}
	if strings.HasPrefix(s, "/") {
		return errors.New("目录名不能是绝对路径：" + raw)
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." || seg == "." {
			return errors.New("目录名含穿越段：" + raw)
		}
	}
	return nil
}

// countTplFiles 数一数一个目录下有多少份 .html 模板（给删除前的那句确认用）。
// 只数 .html/.htm：配套数据 .json 不算一份模板（与列举口径同一把尺）。
func countTplFiles(absDir string) int {
	n := 0
	_ = filepath.Walk(absDir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		lower := strings.ToLower(info.Name())
		if strings.HasSuffix(lower, ".html") || strings.HasSuffix(lower, ".htm") {
			n++
		}
		return nil
	})
	return n
}

// ─────────────────────────────────────────────────────────── 在文件管理器里露出来

// TemplateRevealDir 把模板库树上的一枚节点翻成**该交给系统文件管理器的那一个目录**。
//
// rawPath 是树上那一行的 `path`（相对库根、模板去扩展名，见 TplNode.Path 的契约），
// 空串＝库根那一层（面板上右键空白处那一条）。返回值一定是一个**当前存在的目录**：
//   - 目录行 → 它自己；
//   - 模板行 → 它所在的那一层（与右侧「文件」面板那条「在资源管理器中打开」同一个口径，
//     见 web/handler 的 filesOpen：文件不给「选中它」，只打开装着它的那一层，两边同一条腿）；
//   - 空白处 → 库根 `<数据根>/template`。
//
// 三条尺都是这一族里已有的那一把，不是新长的：
//  1. 逐段校验、**不净化**（与 DeleteTemplateDir 同一只手）：把 `a/../../x` 静默洗成 `a/x`
//     再去开目录，用户看到的是「开错了地方」，比当场报死难查得多。
//  2. 落点必须仍在库内（insideLibrary）：这一条口给的是「动一次盘外的可见副作用」，
//     界外一律拒。
//  3. 模板那一枚不靠 `path + ".html"` 猜文件名，而是在它所在那一层按 **tplIDOf** 找真名——
//     列举那一趟用的就是这一把尺（`.htm` 与大写扩展名都会让拼接法落空，而那一行明明在树上列着）。
//
// 找不到对应盘上东西时报错（不回落库根）：树是缓存的，别的窗口删掉之后这里点一下什么都不开，
// 读起来就是「这一行坏了」；报错文案里点名让他先刷新，那条动作面板上本来就有。
func TemplateRevealDir(baseDir, rawPath string) (string, error) {
	if strings.TrimSpace(baseDir) == "" {
		return "", errors.New("没有可用的数据根目录，打不开模板库——请先在设置里配置工作目录")
	}
	lib := libraryDir(baseDir)
	rel := strings.Trim(strings.TrimSpace(rawPath), "/")
	if rel == "" {
		return lib, nil // 库根：右键空白处那一条，开的就是模板库这一层
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." || cleanTplSegment(seg) != seg {
			return "", errors.New("路径不合法：" + rawPath)
		}
	}
	abs := filepath.Join(lib, filepath.FromSlash(rel))
	if !insideLibrary(baseDir, abs) {
		return "", errors.New("路径不合法：" + rawPath)
	}
	if info, err := os.Stat(abs); err == nil && info.IsDir() {
		return abs, nil
	}
	// 不是目录 ⇒ 按模板那一行的写法找它盘上那枚真文件，找到了就开**它所在的那一层**。
	// abs 本身也可能就是一条带扩展名的写法（面板递来的都是去扩展名那一种，这里不额外判）。
	dir, leaf := filepath.Dir(abs), filepath.Base(abs)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", errors.New("盘上没有这一份：" + rel + "（先点「刷新」把树重新拉一次）")
	}
	for _, e := range ents {
		if !e.IsDir() && tplIDOf(e.Name()) == leaf {
			return dir, nil
		}
	}
	return "", errors.New("盘上没有这一份：" + rel + "（先点「刷新」把树重新拉一次）")
}

// ─────────────────────────────────────────────────────────── 模板移动

// MoveTemplate 把一份模板（连同配套数据 .json）搬到 toDir 那一层，返回搬完之后的新 id。
//
// toDir 为空＝搬回库根。这是 2026-10-24 撤掉 .layout.json 台账之后顶上来的一条真路：
// 台账那套只能表达「出厂那一枚在树上挂在哪一行」，盘上那份文件从没真的动过——
// 现在树就是盘，移动是一次 rename，用户模板之间走这同一条闸、同一种搬法。
//
// 四条口径：
//  1. **出厂那 9 枚不许动**，理由见文件头口径 4；判据走 IsBuiltinSlot，所以裸 id（`classic`，
//     前端树上交回来的那一枚）与带层的盘上路径（`内置/classic`）两条写法都拦得住——只认其中一条，
//     另一条就是这扇闸的旁路。它们在**别的**目录里的同名件（`我的/classic`）已经不是出厂身份，照旧可搬。
//  2. **成对搬**：<id>.html 与 <id>.json 一起走。只搬模板不搬数据，那份数据就留在原地变成孤儿，
//     而新那一行标着「没有配套数据」——预览回落到写死样例，用户以为数据丢了。
//  3. **目标撞名一律报死，不静默改名、不覆盖**：移动是用户点名的一件事，
//     把「目标目录里已经有一份 classic」悄悄洗成「classic-2」，他下次按老名字找就找不到那份了。
//  4. 源与目标两侧都过 insideLibrary：搬出去（../）与搬进来（绝对路径目标）都拒。
func MoveTemplate(baseDir, id, toDir string) (string, error) {
	if strings.TrimSpace(baseDir) == "" {
		return "", errors.New("没有可用的数据根目录，无法移动模板")
	}
	if err := validTplID(id); err != nil {
		return "", err
	}
	to := strings.Trim(strings.TrimSpace(toDir), "/")
	if to != "" {
		if err := rejectEscapePath(to); err != nil {
			return "", err
		}
		to = safeUserTemplateID(to)
		if to == "" {
			return "", errors.New("目标目录名为空")
		}
		absDir := filepath.Join(libraryDir(baseDir), filepath.FromSlash(to))
		if !insideLibrary(baseDir, absDir) {
			return "", errors.New("目标目录名不合法：" + toDir)
		}
		if info, err := os.Stat(absDir); err != nil || !info.IsDir() {
			return "", errors.New("目标目录不存在：" + toDir)
		}
	}
	// 出厂身份（口径 1）：两种写法都拦（裸 id 与 内置/ 那一层的盘上路径），判据只有一处。
	if IsBuiltinSlot(id) {
		return "", fmt.Errorf("出厂模板「%s」固定在模板库的「%s」目录下，不能移动（要改内容就直接编辑它——盘上那一份就是它的全部家当，改过的那一版重启还在）", id, BuiltinDirName)
	}
	// 新 id：主干不变，只换它所在的那一层。
	newID := id[strings.LastIndex(id, "/")+1:]
	if to != "" {
		newID = to + "/" + newID
	}
	if newID == id {
		return id, nil // 本来就在这一层：不算错，也不动盘
	}
	srcHTML := templatePath(baseDir, id)
	dstHTML := templatePath(baseDir, newID)
	if !insideLibrary(baseDir, dstHTML) {
		return "", errors.New("模板 id 不合法：" + newID)
	}
	if fileExists(dstHTML) {
		return "", errors.New("目标目录里已经有一份「" + newID + "」")
	}
	if err := os.Rename(srcHTML, dstHTML); err != nil {
		return "", fmt.Errorf("移动模板失败：%v", err)
	}
	// 配套数据跟着走（口径 2）。
	srcJSON := userDataPath(baseDir, id)
	if fileExists(srcJSON) {
		if err := os.Rename(srcJSON, userDataPath(baseDir, newID)); err != nil {
			// 模板已经搬走了，数据留在原地是个孤儿——一起删掉，
			// 别让下一枚同名模板挂上上一份的数据（与 DeleteUserTemplate 同一个理由）。
			_ = os.Remove(srcJSON)
			return "", fmt.Errorf("移动模板配套数据失败：%v", err)
		}
	}
	// 数据规则同样跟着走（2026-10-26 用户裁定「同住同走」）：它是这一份模板的契约文件，
	// 落在旧那一层就成了没人读得到的孤儿，而「数据规则」那一页照旧显示着按模板现推的那一版——
	// 界面上读起来是「我存过的规则没了」。
	srcSchema := userSchemaPath(baseDir, id)
	if fileExists(srcSchema) {
		if err := os.Rename(srcSchema, userSchemaPath(baseDir, newID)); err != nil {
			_ = os.Remove(srcSchema)
			return "", fmt.Errorf("移动模板数据规则失败：%v", err)
		}
	}
	// 源那一层空了就顺手清掉（与 DeleteTemplateDir 同一口径：留着就是一堆空壳目录）。
	pruneEmptyDirs(baseDir, filepath.Dir(srcHTML))
	return newID, nil
}
