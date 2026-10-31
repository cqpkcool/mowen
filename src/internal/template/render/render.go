// Package render 简历模板渲染与模板库管理（mowen 简历模板助手的核心出口）。
//
// 这一包是那 9 套纯 HTML 主题的**出厂源**与整棵模板库的**唯一读口**：工具侧 render_resume、
// 画布面板的预览、模型调用约束节点取的范例，共用同一处解析，改一套所有出口一起变。
//
// 2026-10-24 存储改址（用户裁定「不要嵌入方式引用，释放到 <数据根>/template/ 按目录管理」）：
// go:embed 只留作**出厂源**——那 9 份在启动时释放成库里「内置」那一层的真文件（只补缺失，已存在一律不动），
// 此后所有读取一律走盘。于是盘上那一棵 template/ 树既是用户的地盘（自建目录、改任何一份内容，
// 重启不冲掉），也是出厂件的居所；面板列出来的、节点读进去的、盘上躺着的，是同一份东西。
//
// 数据结构（ResumeRenderData 及其子结构）原样抄自 magic-resume 的 ResumeData——只抄字段名，
// 不抄它的 React 组件。模板写 {{.Basic.Name}} 这种大写引用、resume.json 写 {"basic":{"name":...}}
// 的小写键，靠 Go struct 的 json tag 把两者对齐；模板没有引用的字段也收着，保证
// 「resume.json 是单一事实来源」不被截断。
package render

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/mowen/mowen-go/src/internal/common"
)

// builtInFS 出厂源那 9 份模板的字节。
//
// 它只在 ReleaseBuiltinTemplates「那一层缺那一份」时读一次（见文件头），运行期没有任何一条
// 读路径经过它——盘上 <数据根>/template/ 才是唯一出口，所以改了盘上那份，所有出口一起变。
//
//go:embed templates/*.html
var builtInFS embed.FS

// builtinNames 出厂模板 id → 中文展示名（与 magic-resume 九套主题一一对应）。
// 这一张表现在同时是三件事的唯一出处：出厂名单（释放哪几份）、展示名（树上那一行叫什么）、
// 身份判据（内置/ 那一层叫这个名字的文件＝出厂件，不可删、不可移动）。
// 顺序无关（BuiltinIDs 会排序），但新增/删改模板必须同步这里与 templates/ 目录。
var builtinNames = map[string]string{
	"classic":    "经典",
	"modern":     "现代",
	"left-right": "左右分栏",
	"timeline":   "时间轴",
	"minimalist": "极简",
	"elegant":    "优雅",
	"creative":   "创意",
	"editorial":  "杂志",
	"swiss":      "瑞士",
}

// ─────────────────────────────────────────────────────────── 数据契约
//
// 字段名（Go 侧大写）= 模板侧引用；json tag（小写）= resume.json 的键。

// ResumeBasic 头部基本信息。
type ResumeBasic struct {
	Name              string `json:"name"`
	Title             string `json:"title"`
	Email             string `json:"email"`
	Phone             string `json:"phone"`
	Location          string `json:"location"`
	BirthDate         string `json:"birthDate"`
	EmployementStatus string `json:"employementStatus"`
	GithubKey         string `json:"githubKey"`
	GithubUseName     string `json:"githubUseName"`
	Photo             string `json:"photo"`
}

// ResumeExpItem 工作经历条目。
type ResumeExpItem struct {
	Company  string `json:"company"`
	Position string `json:"position"`
	Date     string `json:"date"`
	Details  string `json:"details"`
}

// ResumeProjItem 项目经历条目。
type ResumeProjItem struct {
	Name        string `json:"name"`
	Role        string `json:"role"`
	Date        string `json:"date"`
	Description string `json:"description"`
	Link        string `json:"link"`
}

// ResumeCustomItem 自定义栏目条目。
type ResumeCustomItem struct {
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle"`
	DateRange   string `json:"dateRange"`
	Description string `json:"description"`
}

// ResumeRenderData 渲染一份简历所需的全部数据，结构镜像 magic-resume 的 ResumeData。
//
// 用结构体而不是 map：模板写的是 {{.Basic.Name}} 这种大写字段路径，若喂 map，模板引擎会去找
// key "Basic"（而 JSON 里是 "basic"），整份渲染成空。struct + json tag 是唯一能让
// 「小写 JSON 键 ↔ 大写模板引用」对齐且不报错的方式。
type ResumeRenderData struct {
	Basic                 ResumeBasic                   `json:"basic"`
	Experience            []ResumeExpItem               `json:"experience"`
	Projects              []ResumeProjItem              `json:"projects"`
	Certificates          []map[string]any              `json:"certificates"`
	Publications          []map[string]any              `json:"publications"`
	CustomData            map[string][]ResumeCustomItem `json:"customData"`
	SkillContent          string                        `json:"skillContent"`
	SelfEvaluationContent string                        `json:"selfEvaluationContent"`
	MenuSections          []map[string]any              `json:"menuSections"`
	GlobalSettings        map[string]any                `json:"globalSettings"`
}

// ─────────────────────────────────────────────────────────── 内置模板

// TemplateMeta 模板库里的一项（出厂件或用户上传的）。
type TemplateMeta struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Builtin bool   `json:"builtin"`
	// HasData 这一项有没有配套数据（<id>.json，见 userdata.go）。
	// 2026-10-26 起**只作存量账**：新的上传不再写配套数据（用户裁定「预览示例不需要，砍掉」），
	// 判据仍看盘上文件在不在——早先传过的那些模板盘上还留着一份 .json，删模板时照样要一起删。
	HasData bool `json:"hasData"`
	// HasSchema 这一项有没有落盘的数据规则（<id>.schema.json，见 userschema.go）。
	// 面板按它决定「数据规则」那一页显示的是盘上那一版还是现推的那一版，以及删模板时那句回执
	// 要不要点名「连规则文件一起删」。新上传的模板恒为 true（上传那一趟顺手推导落盘）。
	HasSchema bool `json:"hasSchema"`
}

// BuiltinIDs 出厂模板 id（按字典序）。
func BuiltinIDs() []string {
	ids := make([]string, 0, len(builtinNames))
	for id := range builtinNames {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// BuiltinName 出厂模板的中文名；非出厂返回空串。
func BuiltinName(id string) string { return builtinNames[id] }

// IsBuiltin 入参是不是一枚出厂模板 id（比的是这张名单，不看盘）。
func IsBuiltin(id string) bool { _, ok := builtinNames[id]; return ok }

// BuiltinDirName 出厂那 9 枚住在模板库里的**那一层目录名**（相对库根，2026-10-24 用户裁定真搬家）。
// 它不是从前那种虚拟组：盘上真有这么一个目录，能进能退，右键那几条（删除 / 在里面建目录 /
// 把选中的模板移进来）都真的执行得动。
const BuiltinDirName = "内置"

// templateRel 一枚 id → 库内**盘上真实**的相对路径（去扩展名）。这是全站唯一那条别名腿。
//
// 裸名且是出厂 id ⇒ 内置/<id>；其余原样。为什么非要有这一条：id 那一侧一个字都不许改
// （存量画布的 workConfig.theme 里存的就是裸名 classic，classic 又是「读不到模板」那一路的回落缺省
// 主题），而盘上那一份现在住在 内置/ 下面——「名字」与「位置」在出厂这 9 枚上第一次不重合。
//
// ⚠ 凡是**拼路径**的地方都必须过这一条，一处都不许漏：templatePath 与 userDataPath 共用它，
// 少过一处的表现是「id 读得到、写的却是另一个文件」（模板与配套数据串台）。
func templateRel(id string) string {
	if !strings.Contains(id, "/") && IsBuiltin(id) {
		return BuiltinDirName + "/" + id
	}
	return id
}

// idOfTemplateRel templateRel 的反向：一枚盘上相对路径 → 它在 id 空间里的那一枚名字。
// 出厂件交出去的是裸名（与搬家前逐字相同），其余路径原样。
func idOfTemplateRel(rel string) string {
	if strings.HasPrefix(rel, BuiltinDirName+"/") {
		if leaf := rel[len(BuiltinDirName+"/"):]; IsBuiltin(leaf) {
			return leaf
		}
	}
	return rel
}

// IsBuiltinSlot 一枚 id 或一枚盘上相对路径指的是不是出厂那 9 枚之一（两种写法都认）。
// 删除与移动那两条闸按它判——只看裸名的话，搬进 内置/ 之后出厂件就成了可删可移的普通行。
func IsBuiltinSlot(rel string) bool { return IsBuiltin(idOfTemplateRel(rel)) }

// releaseMu 护住释放这一趟：启动释放与读口那次惰性自愈可能同时来补同一份文件，
// 两条 WriteFile 交错会让读到的那一份是半截 HTML（模板语法被截断，报错还指向用户的样式）。
var releaseMu sync.Mutex

// ReleaseBuiltinTemplates 把出厂那 9 份 HTML 释放进模板库的 内置/ 那一层
// （<baseDir>/template/内置/，2026-10-24 用户裁定「真搬家」；从前它们躺在库根）。
//
// 三条口径：
//  1. **只补缺失，已存在一律不动**（用户裁定）：盘上那份是用户的地盘，他改过的版式
//     每次启动被冲回出厂值＝偷偷吃用户的编辑；代价是出厂件后来改了版式，存量机器看不到
//     新版本——这一条与画布模板那条陈旧性是同一个形状，要生效得删掉盘上那一份再重启。
//  2. **只看 内置/ 那一层**：出厂身份的判据就是「那一层叫这个名字的文件」（见 templateRel
//     与 tree.go 口径 4），所以往别的目录里塞一份同名的经典版式不会把出厂件挡掉。
//  3. 单个文件写失败不中断其余：一次卡住就把后面八套永远留在没落盘的状态，那才是最坏的结果。
//
// 返回这次真的新建出来的 id 清单（供调用方记一笔日志）与失败汇总。baseDir 为空报错。
func ReleaseBuiltinTemplates(baseDir string) ([]string, error) {
	if strings.TrimSpace(baseDir) == "" {
		return nil, fmt.Errorf("没有可用的数据根目录，无法释放出厂模板")
	}
	releaseMu.Lock()
	defer releaseMu.Unlock()
	var released []string
	var errs []string
	// **先搬家、再补缺**——这个先后是承重的（理由见 moveBuiltinsIntoGroupDir 上面那段），
	// 所以做进同一枚锁、放在同一趟里，而不是写在每个调用方的注释里指望人遵守。
	// 搬动过的 id 不记进 released：那一路的语义是「这次真的新建了哪几份」，搬家是移动不是新建。
	if _, merr := moveBuiltinsIntoGroupDir(baseDir); merr != nil {
		errs = append(errs, merr.Error())
	}
	dir := filepath.Join(libraryDir(baseDir), BuiltinDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建模板库目录失败：%w", err)
	}
	for _, id := range BuiltinIDs() {
		p := filepath.Join(dir, id+".html")
		if fileExists(p) {
			continue
		}
		b, err := builtInFS.ReadFile("templates/" + id + ".html")
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s：出厂源读不出来 %v", id, err))
			continue
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			errs = append(errs, fmt.Sprintf("%s：%v", id, err))
			continue
		}
		released = append(released, id)
	}
	if len(errs) > 0 {
		return released, fmt.Errorf("释放出厂模板有 %d 份没成：%s", len(errs), strings.Join(errs, "；"))
	}
	return released, nil
}

// TemplateBytes 取模板库里那一份模板的字节：id 是相对库根的**路径**（去扩展名，见 tree.go 口径 1），
// 出厂那 9 枚交裸名即可（templateRel 把它指到 内置/ 那一层，所以存量画布里存的 classic 照旧读得出）。
//
// 这是运行期唯一一条读模板字节的路（出厂件与用户上传的走同一条，差别只在下面那次自愈）：
// 旧形状里出厂走 embed、用户走盘，两把尺；落成同一棵树之后「读一份模板」只有一件事可做。
// 库里那枚 id 恰好是出厂件、而 内置/ 那一份不在盘上时，先就地把它释放出来再读——
// 不然「面板还没打开过就跑画布」这一趟会因为 classic.html 不在而报死，而那是程序自己该补齐的东西。
func TemplateBytes(baseDir, id string) ([]byte, error) {
	if strings.TrimSpace(baseDir) == "" {
		return nil, fmt.Errorf("没有可用的数据根目录，读不到模板：%s", id)
	}
	if err := validTplID(id); err != nil {
		return nil, err
	}
	p := templatePath(baseDir, id)
	if !insideLibrary(baseDir, p) {
		return nil, fmt.Errorf("模板 id 不合法：%s", id)
	}
	b, err := os.ReadFile(p)
	if err != nil && os.IsNotExist(err) && IsBuiltinSlot(id) {
		if _, rerr := ReleaseBuiltinTemplates(baseDir); rerr != nil {
			return nil, fmt.Errorf("释放出厂模板 %s 失败：%w", id, rerr)
		}
		b, err = os.ReadFile(p)
	}
	if err != nil {
		return nil, fmt.Errorf("读取模板 %s 失败：%w", id, err)
	}
	return b, nil
}

// BuiltinBytes 取出厂模板的字节（盘上那一份）。入参不是出厂 id 时报错——
// 调用方拿它当「我知道这是出厂件」的断言用，别让它静默读出一枚同名用户模板。
func BuiltinBytes(baseDir, id string) ([]byte, error) {
	if !IsBuiltin(id) {
		return nil, fmt.Errorf("出厂模板不存在：%s（可选 %s）", id, strings.Join(BuiltinIDs(), " / "))
	}
	return TemplateBytes(baseDir, id)
}

// ListTemplates 列模板库：出厂那 9 套在前（按 id 序），用户上传的在后（均按 id 排序）。
// baseDir 为用户模板库的**数据根**（其下 template/ 才是库，空串＝库里列不出东西）。
//
// 只列根层、跳过目录：这是平表读口，树形读口见 ListTemplateTree。模板库一变成树，
// 这一路就只作向后兼容（子目录里的模板它看不见）。
//
// ⚠ 出厂那 9 套 2026-10-24 起**不在库根**（住在 template/内置/，见 templateRel），
// 所以它们这一截不能靠扫根层扫出来，而是按名单 + 各自的落点逐枚现问盘上有没有。
// 「列得出」这件事是这一路的合同（旧读者按它取缺省主题），别改回扫目录。
func ListTemplates(baseDir string) []TemplateMeta {
	metas := make([]TemplateMeta, 0, len(builtinNames)+4)
	if strings.TrimSpace(baseDir) == "" {
		return metas
	}
	for _, id := range BuiltinIDs() {
		if !fileExists(templatePath(baseDir, id)) {
			continue // 出厂件被删过又还没补回来（下一次读会惰性补），这一路不许凭空造一行
		}
		metas = append(metas, TemplateMeta{ID: id, Name: BuiltinName(id), Builtin: true, HasData: HasUserData(baseDir, id), HasSchema: HasUserSchema(baseDir, id)})
	}
	entries, err := os.ReadDir(libraryDir(baseDir))
	if err != nil {
		return metas
	}
	var loose []TemplateMeta
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		id := tplIDOf(e.Name())
		if id == "" || IsBuiltin(id) {
			continue // 库根那枚同名的不是出厂件（出厂身份只看 内置/ 那一层，见 tree.go 口径 4）
		}
		loose = append(loose, TemplateMeta{ID: id, Name: id, HasData: HasUserData(baseDir, id), HasSchema: HasUserSchema(baseDir, id)})
	}
	sort.Slice(loose, func(i, j int) bool { return loose[i].ID < loose[j].ID })
	return append(metas, loose...)
}

// RenderBuiltin 用出厂模板渲染配套数据，返回完整 HTML。
func RenderBuiltin(baseDir, id string, data []byte) ([]byte, error) {
	b, err := BuiltinBytes(baseDir, id)
	if err != nil {
		return nil, err
	}
	return RenderBytes(b, id, data)
}

// RenderBytes 用任意一份模板字节（内置或用户上传）渲染一份配套数据，返回完整 HTML。
// name 仅用于模板命名（错误定位），不参与渲染。
//
// 数据侧**不再解进 ResumeRenderData**（2026-10-24 通用化）：模板库从只管简历改成管任意文档，
// 配套数据的键由模型按模板引用到什么就写什么，没有一份结构体能提前描述它。
// 改成 generic → docValue 归一 → 交给模板，于是同一台引擎既渲得出内置那 9 套
// （它们写的是 {{.Basic.Name}} 这种大写字段名），也渲得出新上传文档整理出来的模板。
func RenderBytes(tplBytes []byte, name string, data []byte) ([]byte, error) {
	var generic any
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &generic); err != nil {
			return nil, fmt.Errorf("配套数据不是合法 JSON：%w", err)
		}
	}
	tpl, err := ParseTemplate(tplBytes, name)
	if err != nil {
		return nil, err
	}
	root := docValue(generic)
	m, _ := root.(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	// 模板引用到、数据里却没有的那个根名补一枚空对象。
	//
	// 为什么必须补：map 版下 `{{.Basic.Name}}` 在 basic 整个缺失时拿到的是 nil，
	// 再取 .Name 就是「nil pointer evaluating」——**整份模板执行到那一处就中断**，后面全没了。
	// 结构体版没有这一说（字段恒存在，缺的是空串），所以这是切到 map 之后新长出来的失败模式。
	// 补一枚空对象后 `.Basic.Name` 落到「对象里没有这个键」＝空串，与结构体版逐字一致。
	for _, r := range DocRoots(string(tplBytes)) {
		if _, has := m[r]; !has {
			m[r] = map[string]any{}
		}
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, m); err != nil {
		return nil, fmt.Errorf("模板执行错误（%s）：%w", name, err)
	}
	return buf.Bytes(), nil
}

// DocRoots 这份模板里引用到的**根名**去重合集（按字典序）。
//
// 与 TemplateRoots 的区别：TemplateRoots 答的是「契约里有哪些根」（反射 ResumeRenderData 得来，
// 通用化之后它只服务简历画布那条链路），DocRoots 答的是「**这一份模板实际写了哪些根**」——
// 通用模板的根名由模型自定，没有结构体可反射，只能从模板文本里认。
//
// 取每个动作里**第一个**字段引用：{{.Basic.Name}} 的根是 Basic，
// {{range $title, $items := .CustomData}} 的根是 CustomData；
// 循环体内的 .Company 是子字段，它所在的动作第一个引用就是它，补到顶层也只是一枚空对象，无害。
func DocRoots(html string) []string {
	seen := map[string]bool{}
	var out []string
	for _, act := range templateActionRe.FindAllStringSubmatch(html, -1) {
		m := docFieldRe.FindStringSubmatch(act[1])
		if m == nil || seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		out = append(out, m[1])
	}
	sort.Strings(out)
	return out
}

// docFieldRe 一个字段引用 `.<标识符>`（取动作里第一个即根名）。
//
// 字符集与词法器同源（`\p{L}`/`\p{Nd}`/下划线，首字符不许是数字）：中文栏目名做根名时它必须认得，
// 否则 {{.床带数据推入}} 在渲染侧不会被补上那枚空对象、DocRoots 也报不出这一栏，
// 而模板解析（text/template 自己）是收中文标识符的——两处不一致就会「页面局部空白」。
// 这里**允许**首字符大写（.Basic/.CustomData 那族 Go 字段名写法），数据侧那条禁令（docKeyRune）
// 管的是 JSON 键与别名相撞，与模板引用侧无关。
var docFieldRe = regexp.MustCompile(`\.([\p{L}_][\p{L}\p{Nd}_]*)`)

// docValue 把解出来的通用 JSON 值归一成模板能直接引用的形状：
// **每一层对象都同时挂上原键与「首字母大写」的那一个别名**。
//
// 为什么必须挂别名：模板侧的引用是大写字段名（{{.Basic.Name}}，Go 模板对 map 只按键查），
// 而数据侧的键是小写（basic.name，JSON 的惯例）。两边各让一步都不行——
// 逼数据写成大写键，一份 resume.json 就要与全仓其余出口的口径分家；
// 逼模板写小写，内置那 9 套全部作废。别名的代价是每层多一倍键，换来的是两侧都维持原样。
//
// 缺的键由 missingkey=zero 兜成空串（实测：map[string]any 下缺键渲染为空串，不是 <no value>），
// 所以「数据比模板少写几栏」照旧渲染得出东西，与结构体版的行为一致。
func docValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t)*2)
		for k, val := range t {
			nv := docValue(val)
			out[k] = nv
			if up := upperFirstKey(k); up != k {
				out[up] = nv
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = docValue(e)
		}
		return out
	default:
		return v
	}
}

// upperFirstKey 键名的「首字母大写」别名；首字符不是 ASCII 小写字母（中文键、已大写、数字开头）
// 时原样返回——给中文键加别名加不出大写，给已大写的加会撞同一个键。
func upperFirstKey(k string) string {
	if k == "" {
		return k
	}
	c := k[0]
	if c < 'a' || c > 'z' {
		return k
	}
	return string(rune(c-'a'+'A')) + k[1:]
}

// ParseTemplate 只解析不执行：这一份模板字节是不是合法的 Go 模板。
//
// 为什么单独开一个出口：上传那一刻要在**没有数据**的情况下先判「用户交上来的到底是不是一份模板」
// （有模板语法但解析不过 ＝ 一份坏模板，要交回模型去修；解析得过 ＝ 模板原样留着，只补配套数据）。
// 走 RenderBytes 判这件事就得先造一份假数据，而「执行成功」与「语法合法」是两件事：
// 语法合法但引用了契约外字段的模板在 missingkey=zero 下照样执行成功，反之造出来的假数据
// 会让「渲染结果里有没有姓名」这类判据失真。
func ParseTemplate(tplBytes []byte, name string) (*template.Template, error) {
	tpl, err := template.New(name).Option("missingkey=zero").Parse(string(tplBytes))
	if err != nil {
		return nil, fmt.Errorf("模板语法错误（%s）：%w", name, err)
	}
	return tpl, nil
}

// ─────────────────────────────────────────────────────────── 模板库落盘

// libraryDir 模板库根目录：**<数据根>/work/template/**。
// 出厂那 9 份与用户上传的模板同住这一棵树（2026-10-24 用户裁定，旧名 resume-templates/；
// 2026-10-27 与暂存、上传附件一起收进 <数据根>/work 这一圈，见 ResumeLibraryBase）。
func libraryDir(baseDir string) string {
	return filepath.Join(baseDir, common.WorkDirName, common.TemplateDirName)
}

// ResumeLibraryBase 模板库的基目录 —— **数据根本身**，圈内那一层由 libraryDir 拼
// （<数据根>/work/template/，见 libraryDir）。
//
// 2026-10-24 起不再按员工工作目录分家（旧状是每个员工一份 `<工作目录>/resume-templates/`）：
// 出厂那 9 套对哪个员工都一视同仁，新增的也该一视同仁——换一个员工就看不到自己刚传的那份，
// 读起来就是「模板丢了」，而盘上那份文件好好地躺在另一个员工的目录里。
// 面板（web/handler）与执行链路（loop/nodes）各解各的、却必须解出同一处（两处不同＝
// 「面板上选得出、节点里读不到」这条静默失败的起手式），所以这条规则只写在这里，两边都调它。
//
// 2026-10-27 那一棵搬进 work/ 圈（文件工具的沙箱因此只多认一枚前缀）。旧的
// <数据根>/template 由 config 的 migrateIntoWork 在启动时整棵改名搬进去；搬不动就原样
// 留着并 WARN，绝不覆盖。基目录保持「数据根」而不是改成 <数据根>/work，是为了让
// 「base 是谁」这一件事只有一种说法：节点、面板、工具三处传的都是数据根。
func ResumeLibraryBase(dataRoot string) string {
	return strings.TrimSpace(dataRoot)
}

// unsafeIDChars 一段路径里不许出现的字符（Windows 文件名非法字符 + 控制字符）。
// 分隔符 `/` 与 `\` 不在这里判：路径先按分隔符切成段，段内再过这一条（见 tree.go）。
var unsafeIDChars = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)

// safeUserTemplateID 见 tree.go：模板库的 id 是**相对路径**（`a/b/我的模板`），
// 净化逐段进行（旧的「只取 basename」会把目录信息整段丢掉）。
// 定义与使用都在 tree.go，这里只留这一句指路，免得在两个文件里各长一份。

// templatePath 模板 id → 绝对落盘路径（id 是相对库根的路径，去扩展名）。
// 出厂那 9 枚经 templateRel 指到 内置/ 那一层，其余 id 原样（别名腿只有那一条，见上面）。
func templatePath(baseDir, id string) string {
	return filepath.Join(libraryDir(baseDir), filepath.FromSlash(templateRel(id))+".html")
}

// SaveUserTemplate 保存（覆盖式）一份模板 HTML，出厂那 9 份同样走这一条（改的就是盘上那一份）。
// rawID 为用户给的文件名/标识（会被净化）；返回最终使用的模板 id。
func SaveUserTemplate(baseDir, rawID, html string) (string, error) {
	if baseDir == "" {
		return "", fmt.Errorf("没有可用的数据根目录，无法保存模板")
	}
	id := safeUserTemplateID(rawID)
	// 建的是**这份模板的父目录**而不只是库根：模板库是树，id 可以带目录（`a/b/x`），
	// 只建库根的话往一个还没建的子目录里导模板会当场「找不到路径」——
	// 而面板上那一趟已经等过模型整理完了，失败在这一步等于白跑。
	p := templatePath(baseDir, id)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", fmt.Errorf("创建模板目录失败：%w", err)
	}
	// 二次校验：解析结果必须仍落在模板库内（防净化后的 id 仍带穿越）。
	if !insideLibrary(baseDir, p) {
		return "", fmt.Errorf("模板 id 不合法：%s", id)
	}
	if err := os.WriteFile(p, []byte(html), 0o644); err != nil {
		return "", fmt.Errorf("写入模板文件失败：%w", err)
	}
	return id, nil
}

// DeleteUserTemplate 删除一份用户上传的模板（出厂那 9 份不可删），配套数据与数据规则一并删。
//
// 两枚陪同文件都必须跟着走：留下一个 `<id>.json` / `<id>.schema.json` 孤儿，下次同名模板传进来
// 就会带上上一份的数据与规则（HasUserData / HasUserSchema 只看文件在不在），
// 预览渲的是别人的简历、规则说着上一份模板的话——那是一条没有任何回执的串台。
func DeleteUserTemplate(baseDir, id string) error {
	if IsBuiltinSlot(id) {
		return fmt.Errorf("出厂模板不可删除：%s（它是程序自带的版式，删了下次启动会按出厂那份补回来）", id)
	}
	if baseDir == "" {
		return fmt.Errorf("没有可用的数据根目录")
	}
	if err := validTplID(id); err != nil {
		return err
	}
	p := templatePath(baseDir, id)
	clean := filepath.Clean(p)
	if !insideLibrary(baseDir, clean) {
		return fmt.Errorf("模板 id 不合法：%s", id)
	}
	if err := os.Remove(clean); err != nil {
		return fmt.Errorf("删除模板失败：%w", err)
	}
	deleteUserData(baseDir, id)
	deleteUserSchema(baseDir, id)
	return nil
}

// tplIDOf 一个盘上文件名 → 模板 id（去扩展名，点开头与不认识的后缀返回空串）。
// 列举（平表与树）与删除计数共用这一把尺，别在各处各写一遍 TrimSuffix(".html")。
func tplIDOf(name string) string {
	if strings.HasPrefix(name, ".") {
		return ""
	}
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, ".html") && !strings.HasSuffix(lower, ".htm") {
		return ""
	}
	return trimTplExt(name)
}
