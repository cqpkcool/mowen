package render

// userschema.go：一份模板的「数据规则」（<id>.schema.json，2026-10-26 用户裁定新增）。
//
// 形状与 userdata.go 那一族同一套写法（同目录、同主干、同防穿越、删改移动同走），
// 差别在**谁写它**：配套数据是上传那一趟由后台 agent 整理出来的、人改不动；
// 数据规则是先由模板推导一份落盘、之后**人在面板上改的那一份就是准的**。
//
// 为什么要落盘（2026-10-26 用户裁定「数据规则需要每个模板对应一个文件」）：
// 它是模板的影子——模板改了它可以不跟着变，也可以被人在模板没动的情况下改宽改严
// （例如把某一栏从「文字」改成「列表」、或多声明一栏下游要用的字段）。
// 落盘之后它就是这一份模板的**契约文件**：面板读它、保存它、删模板删它、搬模板搬它。
//
// 四条口径，改这一族前先读：
//  1. **盘上有就认盘上那一版**，没有才按模板字节现推（见 handler 的 getResumeTemplateSchema）。
//     反过来的顺序（每打开一次就用模板重推一遍盖掉文件）会把人改过的规则静默冲掉——
//     而「改了没生效、也没报错」正是这一栏最贵的那种错。
//  2. 与 .html 同目录同主干，所以列举仍只按 .html 计数——它不是一项独立模板
//     （`<id>.schema.json` 的后缀不会被 tplIDOf 认成模板，见 render.go 那一条）。
//  3. 防穿越与 .html 同一只手：路径一律由 userSchemaPath 拼并校验仍落在模板目录内。
//  4. 删模板、搬模板必须带着它一起走（DeleteUserTemplate / MoveTemplate 各一处）：
//     留下一枚孤儿，下次同名模板传进来就会挂上上一份规则——一条没有回执的串台。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// userSchemaExt 数据规则的扩展名（与模板的 .html 同主干）。
//
// 用 `.schema.json` 而不是 `.json`：后者是配套数据那一族在用（旧的上传件盘上还留着），
// 两族同住一层时一个 `<id>.json` 到底是数据还是规则只能靠猜——而猜错的那一次，
// 界面上读到的是「这份模板的规则是一份简历」（或反过来）。
const userSchemaExt = ".schema.json"

// userSchemaPath 模板 id → 数据规则的绝对路径，并校验仍落在模板库内（防穿越）。
// 与 templatePath / userDataPath 共用同一条别名腿（templateRel）：出厂那 9 枚的模板与规则
// 必须落在同一层（内置/ 里），各拼各的表现是「模板搬到 内置/ 了、规则还留在库根」。
func userSchemaPath(baseDir, id string) string {
	return filepath.Join(libraryDir(baseDir), filepath.FromSlash(templateRel(id))+userSchemaExt)
}

// SaveUserSchema 保存（覆盖式）一份模板的数据规则。id 为模板库里那个 id。
//
// 只做「是不是一份合法 JSON 对象」这一条判据，不做「像不像 JSON Schema」——
// 那一格是用户的地盘：他要写一条模板推不出来的约束（例如某一栏必填、某一栏最长多少字），
// 正是这一份文件存在的理由。更深的对错由下游渲染与校验那一刻给，不在保存这一刻拦。
func SaveUserSchema(baseDir, id string, schema []byte) error {
	if baseDir == "" {
		return fmt.Errorf("没有可用的数据根目录，无法保存数据规则")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("缺少模板 id，无法保存数据规则")
	}
	if err := validTplID(id); err != nil {
		return err
	}
	if err := CheckSchemaBytes(schema); err != nil {
		return err
	}
	p := userSchemaPath(baseDir, id)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("创建模板目录失败：%w", err)
	}
	if !insideLibrary(baseDir, p) {
		return fmt.Errorf("模板 id 不合法：%s", id)
	}
	if err := os.WriteFile(p, schema, 0o644); err != nil {
		return fmt.Errorf("写入数据规则失败：%w", err)
	}
	return nil
}

// UserSchemaBytes 取一份模板的数据规则；没有那一枚文件时返回的错误可用 os.IsNotExist 判。
func UserSchemaBytes(baseDir, id string) ([]byte, error) {
	if baseDir == "" || strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("读不到数据规则：缺少数据根目录或模板 id")
	}
	if err := validTplID(id); err != nil {
		return nil, err
	}
	p := userSchemaPath(baseDir, id)
	if !insideLibrary(baseDir, p) {
		return nil, fmt.Errorf("模板 id 不合法：%s", id)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil, fmt.Errorf("数据规则文件是空的：%s", id)
	}
	return b, nil
}

// HasUserSchema 这份模板有没有落盘的数据规则（判「没有」而不是报错，与 HasUserData 同一手：
// 坏 id 与「这份还没存过规则」对调用方是同一件事，都不去读）。
func HasUserSchema(baseDir, id string) bool {
	if baseDir == "" || strings.TrimSpace(id) == "" {
		return false
	}
	if validTplID(id) != nil {
		return false
	}
	p := userSchemaPath(baseDir, id)
	if !insideLibrary(baseDir, p) {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Size() > 0
}

// deleteUserSchema 删掉数据规则。**没有那一枚文件不算失败**：出厂那 9 套与早于这一族上传的
// 模板都没有它，删模板这件事不该因为「顺带那份不存在」而报死。
func deleteUserSchema(baseDir, id string) {
	if baseDir == "" || strings.TrimSpace(id) == "" {
		return
	}
	p := userSchemaPath(baseDir, id)
	if !insideLibrary(baseDir, p) {
		return
	}
	_ = os.Remove(p)
}

// CheckSchemaBytes 一份数据规则能不能落盘的唯一判据：非空、是合法 JSON、且顶层是对象。
//
// 只判这三条，不判它是不是某一版 JSON Schema：这一格是给人写约束用的，
// 判太严的结果是「模板推得出来的能存、人加的那一条存不进去」，而后者正是落盘的理由。
func CheckSchemaBytes(schema []byte) error {
	if len(strings.TrimSpace(string(schema))) == 0 {
		return fmt.Errorf("数据规则是空的，没有保存")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(schema, &obj); err != nil {
		return fmt.Errorf("数据规则不是合法 JSON（%v）——没有保存", err)
	}
	if obj == nil {
		return fmt.Errorf("数据规则的顶层必须是一个对象（{...}）——没有保存")
	}
	return nil
}

// SchemaRootsOf 一份数据规则文本 → 它声明的顶层栏目名（字典序）。
//
// 「必须写出内容的栏目」那一格的取值域以前只能由模板推导（DocSchema.Roots）；规则落盘之后
// 取值域必须跟着改成**文件里那一版**——否则人在规则里加了一栏，勾选框那一格照样列不出来，
// 「改了没生效」就从规则正文蔓延到配置那一格。
// 读不出来（不是对象 / 没有 properties）时返回 nil，由调用方回落到模板推的那一版。
func SchemaRootsOf(schema []byte) []string {
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if len(schema) == 0 || json.Unmarshal(schema, &doc) != nil {
		return nil
	}
	if len(doc.Properties) == 0 {
		return nil
	}
	out := make([]string, 0, len(doc.Properties))
	for k := range doc.Properties {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// UserSchemaFile 这份模板的数据规则文件名（只有主干之后那一截，例如「我的模板.schema.json」）。
// 面板「数据规则」页顶部念它：那一格要让人知道改的是盘上哪一枚文件，而不是一份看不见的推导结果。
func UserSchemaFile(id string) string {
	return filepath.Base(filepath.FromSlash(templateRel(id))) + userSchemaExt
}
