// docschema.go：从**模板文本本身**反推配套数据的形状（2026-10-25 通用文档模板助手第一层）。
//
// 为什么要有这一层：contract.go 那把尺的形状来自 Go 结构体 ResumeRenderData 的反射（resumeShape），
// 而模板库通用化之后，没有任何一枚结构体能提前描述用户上传的那份模板要哪些键
// （docdata.go 顶部那两条口径把这件事说死了：只管结构、不管业务含义）。
// 但**模板自己知道**它要什么——`{{.Basic.Name}}`、`{{range .Experience}}{{.Company}}{{end}}`、
// `{{range $title,$items := .CustomData}}` 就是这份数据的声明。本层把这声明读出来，产出三样：
//  1. Skeleton()：进提示词的那份「照这个格式写」的骨架（取代 SchemaHelp() 那份反射骨架）；
//  2. Roots()：顶层栏目键（约束节点 requireSections 那一格的取值域）；
//  3. Unfilled()：模板引用到、而这份数据整根没写的键——**只记 note 不判死**（2026-10-25 用户裁定：
//     泛化后「多余键」「缺失键」都不拦路，闸门只剩 ValidateDocData 那条结构级判据）。
//
// 三条承重口径，改这一层前先读：
//  1. 本层不当裁判。什么是「收得下的 JSON」仍由 docdata.go 的 ValidateDocData 说了算。
//     把两者合成一把尺，就等于把上一轮刚裁掉的「模板没引用的键写了也判死」请回来——
//     而那份数据是交付物本身（docx 会按它出条目），版式暂时不渲它不代表内容该丢。
//  2. 变量绑定必须跟踪。内置 9 套全都写 `{{range $title,$items := .CustomData}}…{{range $items}}{{.Title}}`，
//     不认绑定的话循环体里的 `.Title` 会被当成**根键** title，骨架就教模型把一个栏目名写成顶层键。
//  3. 形状冲突只按宽窄消解，不按出现次序。同一枚路径既被 `{{if}}` 看过又被 `{{range}}` 遍历过，
//     必须是 slice——按「最后一条赢」会让模板里动作的先后决定形状，两份版式相同、动作次序不同的模板
//     会推出两份骨架，那是第二把尺的起手式。
package render

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	ttext "text/template"
	"text/template/parse"
)

// DocSchema 一份模板反推出来的数据形状。
//
// 不可当可变对象往下传：构造完就只读（Skeleton/Roots/Unfilled 都不改内部）。
// 缓存按模板字节的 sha256 建（见 schemaCacheKey），同一份模板反复渲染只推一次。
type DocSchema struct {
	// root 对象层的形状（键→子形状），与 contract.go 的 shape 同一套机器：
	// 骨架那一手直接复用 skeleton()，不在这里再长一份序列化。
	root *shape
	// roots 顶层栏目键（字典序）——面板那一格的取值域，与回执里「这轮模板要哪些栏目」的清单。
	roots []string
	// ordered 顶层栏目键按**模板里第一次被引用的先后**（去重）。导出侧的栏目次序吃这一份：
	// 字典序会把「自我介绍」排在「工作经历」前面，而用户在页面上读到的次序是模板写的次序。
	// 与 roots 同一次推导、同一棵树，不存在两处各排一遍（见 OrderedRoots 那段说明）。
	ordered []string
	// loose 推导期有没有「上下文没建立起来就往里走」的那一拍（认不出被遍历的东西、
	// $var 没绑定、子模板递不进参数）。有的话那些体内的引用会被挂到根层，
	// Unfilled 必须闭嘴——拿一枚假根键去提醒「这栏没填」，代价是用户不再信这条提醒。
	loose bool
}

// snode 构造期的可变形状节点。定完形状再翻成 contract.go 那套不可变 shape。
type snode struct {
	kind   shapeKind
	fields map[string]*snode // kindObject：键→子节点
	elem   *snode            // kindSlice/kindMap：元素/字典值的形状
	// refs 被记过的宽窄（消解时取最宽的那一枚）
	refs map[shapeKind]bool
}

// kindRank 形状宽窄：string < object < slice < map。
//
// 为什么 object 比 string 宽：`{{.Basic}}` 当叶子输出过一次、下一句又写 `{{.Basic.Name}}`，
// 取 string 会把 Name 那一栏整条丢掉（父节点变成标量，子节点无处可挂）。
// 为什么 slice 比 object 宽：`{{if .Experience}}` 记过一次 object 是错的（数组的 truthy 判定），
// 而 range 记的 slice 一定对。
func kindRank(k shapeKind) int {
	switch k {
	case shapeString:
		return 0
	case shapeObject:
		return 1
	case shapeMap:
		return 3
	case shapeSlice:
		return 2
	}
	return 0
}

func (n *snode) widen(k shapeKind) {
	if n.refs == nil {
		n.refs = map[shapeKind]bool{}
	}
	n.refs[k] = true
	if kindRank(k) >= kindRank(n.kind) {
		n.kind = k
	}
}

func (n *snode) field(key string) *snode {
	if n.fields == nil {
		n.fields = map[string]*snode{}
	}
	if c, ok := n.fields[key]; ok {
		return c
	}
	c := &snode{kind: shapeString}
	n.fields[key] = c
	return c
}

func (n *snode) childElem() *snode {
	if n.elem == nil {
		n.elem = &snode{kind: shapeString}
	}
	return n.elem
}

// docSchemaBuilder 一次推导的可变状态。
type docSchemaBuilder struct {
	root  *snode
	vars  map[string]*snode // 变量名（不带 $）→ 它指向的形状节点
	limit int               // 剩余可展开的节点数（防一份刻意套满的模板吃光内存）
	inSet map[string]bool   // 正在展开的 define 名，护住 `{{define "a"}}…{{template "a"}}` 那种自环
	// rootOrder 顶层键第一次被引用到的先后（seen 只为去重，次序全在 rootOrder 里）。
	// 为什么在这里记而不是从 roots 排完再想办法还原：字典序之后「谁先出现在模板里」这件事就丢了，
	// 还原只能靠猜（而猜出来的栏目次序会与页面上的不一致，导出件与网页两份交付各排一遍）。
	rootOrder []string
	rootSeen  map[string]bool
	// loose 见 DocSchema.loose：任何一次「上下文没建立就走进体里」都把它置真。
	loose bool
}

// maxDocSchemaNodes 一次推导最多展开多少个形状节点。
// 内置那 9 套推出来是 20 来个；一份真文档模板不会超过百来个。设上限是为了让
// 「一千层嵌套的恶意模板」当场停下，而不是把服务器内存吃掉——与 docdata.go 的 maxDocDepth 同一条动机。
const maxDocSchemaNodes = 2048

// walkTemplate 从一份模板字节推出形状。解析不过 ⇒ 返回一枚空形状（调用方拿它搭骨架就是 `{}`），
// 不返回 error：这一层不判死，而模板语法能不能解析早在那份模板进库那一刻由 ParseTemplate 判过。
func walkTemplate(html string) *DocSchema {
	b := &docSchemaBuilder{
		root:  &snode{kind: shapeObject, refs: map[shapeKind]bool{shapeObject: true}},
		vars:  map[string]*snode{},
		limit: maxDocSchemaNodes,
		inSet: map[string]bool{},
	}
	tpl, err := ttext.New("docschema").Parse(html)
	if err != nil {
		return b.finish()
	}
	// define 名 → 那棵树。{{template "x" .Foo}} 与 {{block}} 都要按名字找，找不到就按独立根展开。
	trees := map[string]*parse.Tree{}
	for _, a := range tpl.Templates() {
		if a != nil && a.Tree != nil {
			trees[a.Name()] = a.Tree
		}
	}
	if main, ok := trees["docschema"]; ok {
		b.walkTree(main, trees)
	}
	return b.finish()
}

func (b *docSchemaBuilder) walkTree(t *parse.Tree, trees map[string]*parse.Tree) {
	b.walkInTree(t, b.root, trees)
}

// walkInTree 以给定 dot 为上下文走一棵子树（主模板与 define 被调用那一型共用这一条入口）。
//
// inSet 护的是**展开链**上的自环：`{{define "a"}}…{{template "a" .Nested}}…{{end}}` 在渲染期就是
// 无限递归，推导期照它展开会一路套到节点上限，产出一棵几百层 nested 的假骨架喂给模型
// （这一版实测：没有这一条时靠 limit 才没炸栈，骨架照样是垃圾）。
// 顺序调用同一枚 define（`{{template "x" .A}}{{template "x" .B}}`）不受影响——走完就 delete 掉。
func (b *docSchemaBuilder) walkInTree(t *parse.Tree, dot *snode, trees map[string]*parse.Tree) {
	if t == nil || t.Root == nil {
		return
	}
	if b.inSet[t.Name] {
		return
	}
	b.inSet[t.Name] = true
	defer delete(b.inSet, t.Name)
	b.limit--
	if b.limit <= 0 {
		return
	}
	b.walk(t.Root, dot, trees)
}

// walk 走一个节点；dot 是当前上下文指向的形状节点。
func (b *docSchemaBuilder) walk(n parse.Node, dot *snode, trees map[string]*parse.Tree) {
	if b.limit <= 0 || n == nil {
		return
	}
	switch t := n.(type) {
	case *parse.ListNode:
		// 没写 else 的那一型分支上 ElseList 是 (*parse.ListNode)(nil)：装在接口里 **不等于** n == nil，
		// 上面那条拦不住它，直接取 t.Nodes 就是空指针（内置 9 套第一趟就炸在这里）。
		if t == nil {
			return
		}
		for _, c := range t.Nodes {
			b.walk(c, dot, trees)
		}
	case *parse.RangeNode:
		b.walkRange(t, dot, trees)
	case *parse.WithNode:
		b.walkWith(t, dot, trees)
	case *parse.IfNode:
		b.exprs(t.Pipe, dot)
		b.walk(t.List, dot, trees)
		b.walk(t.ElseList, dot, trees)
	case *parse.TemplateNode:
		// `{{block "x" .Foo}}体{{end}}` 在解析期就摊成「一份 define + 一枚同名的 TemplateNode」，
		// 标准库没有独立的 BlockNode（这一版 Go 实测），所以 block 走的就是这一条。
		b.walkTemplateInvoke(t, dot, trees)
	case *parse.ActionNode:
		b.bindDecl(t.Pipe, dot)
		b.exprs(t.Pipe, dot)
	}
}

// walkRange 处理 range：单变量 ⇒ dot 是元素；双变量 ⇒ 被遍历的是**字典**，dot 是字典值。
func (b *docSchemaBuilder) walkRange(t *parse.RangeNode, dot *snode, trees map[string]*parse.Tree) {
	src, ok := b.evalOne(t.Pipe, dot)
	if !ok {
		// 认不出被遍历的东西（`{{range $s}}` 里那个 $s 没绑定过、或 range 走的是函数管道）：
		// **整段不推**并把这一拍记成 loose。按外层 dot 硬走进体内是错的——那会把循环条目的字段
		// 长成顶层键，骨架就教模型把一个数组栏目写成对象。少推一栏只是骨架不全，错推一栏是假契约。
		b.loose = true
		return
	}
	decl := declNames(t.Pipe)
	if src == b.root {
		// `{{range .}}` / `{{range $}}`：被遍历的就是根。这一型**没法表示**——把根 widening 成
		// slice 会让 freezeShape 丢掉根上挂着的字段，骨架变成一份顶层数组，
		// 而 docdata.go 的闸门要求顶层必须是对象，那份数据根本收不下。所以整段不推、记 loose。
		b.loose = true
		return
	}
	switch len(decl) {
	case 2:
		src.widen(shapeMap)
		elem := src.childElem()
		b.vars[decl[1]] = elem
		if decl[0] != "" {
			b.vars[decl[0]] = &snode{kind: shapeString} // 键是字符串，不进形状
		}
		b.walk(t.List, elem, trees)
	case 1:
		src.widen(shapeSlice)
		elem := src.childElem()
		b.vars[decl[0]] = elem
		b.walk(t.List, elem, trees)
	default:
		src.widen(shapeSlice)
		b.walk(t.List, src.childElem(), trees)
	}
	b.walk(t.ElseList, dot, trees)
}

func (b *docSchemaBuilder) walkWith(t *parse.WithNode, dot *snode, trees map[string]*parse.Tree) {
	src, ok := b.evalOne(t.Pipe, dot)
	if !ok {
		b.loose = true // 同 walkRange 那一条：认不出 with 的东西就不硬走体内
		return
	}
	if d := declNames(t.Pipe); len(d) == 1 {
		b.vars[d[0]] = src
	}
	// with 的体在新 dot 下走；src 本身是对象层（里面挂着的字段就是被 with 出来的那些）。
	b.walk(t.List, src, trees)
	b.walk(t.ElseList, dot, trees)
}

// walkTemplateInvoke 处理 {{template "x" .Foo}} 与 {{block}} 的间接层：
// 那份子模板的根 dot ＝ 递进去的那个引用；递不出引用时按独立根展开（宁少推一栏，不可错推一栏）。
func (b *docSchemaBuilder) walkTemplateInvoke(t *parse.TemplateNode, dot *snode, trees map[string]*parse.Tree) {
	var arg *snode
	if t.Pipe != nil {
		for _, c := range t.Pipe.Cmds {
			for _, a := range c.Args {
				if n2, ok := b.resolve(a, dot); ok {
					arg = n2
					break
				}
			}
			if arg != nil {
				break
			}
		}
	}
	sub, has := trees[t.Name]
	if !has || sub.Root == nil {
		return
	}
	b.limit--
	if b.limit <= 0 {
		return
	}
	if arg == nil {
		// `{{template "x"}}` 没递参数 ⇒ 子模板按**当前 dot** 执行（Go 模板的语义就是沿用 dot），
		// 不是按根。拿根当上下文会把子模板的字段整棵挂到顶层去，那是假骨架。
		arg = dot
		if arg == nil {
			arg = b.root
		}
	}
	b.walkInTree(sub, arg, trees)
}

// exprs 登记一条管道里出现的所有引用（叶子按 string 记，更宽的判定由 range/with 那些地方覆盖）。
func (b *docSchemaBuilder) exprs(pipe *parse.PipeNode, dot *snode) {
	if pipe == nil {
		return
	}
	for _, c := range pipe.Cmds {
		for _, a := range c.Args {
			if n2, ok := b.resolve(a, dot); ok {
				n2.widen(shapeString)
			}
		}
	}
	// 管道里的函数名（print/index/eq…）不进形状；子管道在 Cmds 里已展开过，这里不重复走。
}

// evalOne 取管道里第一个认得出的数据引用（range/with 只按第一个决定 dot）。
func (b *docSchemaBuilder) evalOne(pipe *parse.PipeNode, dot *snode) (*snode, bool) {
	if pipe == nil {
		return nil, false
	}
	for _, c := range pipe.Cmds {
		for _, a := range c.Args {
			if n2, ok := b.resolve(a, dot); ok {
				return n2, true
			}
		}
	}
	return nil, false
}

// bindDecl 登记一条**普通动作**里的变量赋值：`{{ $u := .User }}{{ $u.Name }}`。
//
// 这一型赋值既不是 range 也不是 with，标准库只把它记在 ActionNode.Pipe.Decl 上；
// 不在这里绑一下的话，后面每一处 `$u.Name` 都找不到宿主，整份模板被记成 loose、
// Unfilled 从此闭嘴（这一版实测：`{{$x := .A}}{{range $x}}{{.Y}}{{end}}` 推不出 a[].y）。
// 只在「右边第一个认得出的东西是数据引用」时绑：`{{$n := 3}}`、`{{$f := now}}` 一律不绑，
// 因为它们的值不在配套数据里，跟着走只会凭空调出一栏。
func (b *docSchemaBuilder) bindDecl(pipe *parse.PipeNode, dot *snode) {
	d := declNames(pipe)
	if len(d) != 1 || d[0] == "" {
		return
	}
	if n2, ok := b.evalOne(pipe, dot); ok {
		b.vars[d[0]] = n2
	}
}

// resolve 把一个字段/变量引用挂到当前 dot 上并返回它对应的形状节点。
//
// 只认两型：FieldNode（`.A.B` 相对 dot、`$.A.B` 绝对从根）与 VariableNode（`$v` / `$v.A`）。
// 数号/字符串/布尔常量与函数名一律不认（返回 false，调用方自己决定跳过）。
func (b *docSchemaBuilder) resolve(n parse.Node, dot *snode) (*snode, bool) {
	switch t := n.(type) {
	case *parse.FieldNode:
		// 相对 dot 的字段链（`.A.B`）。`$.A.B` 不走这一条——它解成 VariableNode，见下面那一型。
		if dot == nil {
			dot = b.root
		}
		return b.descend(dot, t.Ident)
	case *parse.VariableNode:
		if len(t.Ident) == 0 {
			return nil, false
		}
		if t.Ident[0] == "$" {
			// `$.Basic.Name` 这一型：标准库把它解成 **VariableNode**（Ident 首段是字面 "$"），
			// 不是带空前缀的 FieldNode（这一版实测：按 FieldNode 那一条去认，循环体里的绝对引用会整条丢失，
			// 于是 {{range .Tags}}{{$.Basic.Name}}{{end}} 推不出 basic 那一栏）。
			// 裸 `{{$}}` 走到 descend 的空 ids 上＝根，调用方按 src==root 那一条处理。
			return b.descend(b.root, t.Ident[1:])
		}
		name := strings.TrimPrefix(t.Ident[0], "$")
		if name == "" {
			return nil, false
		}
		cur, has := b.vars[name]
		if !has {
			return nil, false
		}
		return b.descend(cur, t.Ident[1:])
	}
	return nil, false
}

// descend 沿着一串键名往下走，缺的中间层补成对象；记到的叶子按 string 起步。
//
// 这里**不区分绝对与相对**：调用方传进来的 cur 已经是正确的上下文节点（根、或 range/with 的体），
// 所以 `{{range .Experience}}{{.Company}}{{end}}` 里的 Company 落在 experience[].company，
// 而不是顶层 company。内置 9 套全靠这一条才推得对。
func (b *docSchemaBuilder) descend(cur *snode, ids []string) (*snode, bool) {
	if cur == nil {
		cur = b.root
	}
	for _, raw := range ids {
		key := lowerFirstKey(raw)
		if key == "" {
			return nil, false
		}
		b.limit--
		if b.limit <= 0 {
			return cur, false
		}
		// 数组/字典底下取字段（`.Experience.Company` 这种在 range 外写）不合模板语义，
		// 但**不判死**：宁可在它下面挂一枚对象，也别在推导期丢整棵子树。
		if cur.kind == shapeSlice || cur.kind == shapeMap {
			cur = cur.childElem()
		}
		cur.widen(shapeObject)
		if cur == b.root {
			b.noteRootOrder(key)
		}
		next := cur.field(key)
		cur = next
	}
	if cur == nil {
		return nil, false
	}
	return cur, true
}

// noteRootOrder 记下「顶层这一栏被模板先引用到哪一枚」的先后（去重）。
//
// 只在 cur 就是根的那一步记：循环体里的 `.Company` 挂在 experience 的元素上，它不是顶层栏目，
// 记进次序只会让导出件多出一栏数据里根本没有的标题位置，或把真正在用的栏目挤到后面去。
func (b *docSchemaBuilder) noteRootOrder(key string) {
	if key == "" {
		return
	}
	if b.rootSeen == nil {
		b.rootSeen = map[string]bool{}
	}
	if b.rootSeen[key] {
		return
	}
	b.rootSeen[key] = true
	b.rootOrder = append(b.rootOrder, key)
}

// declNames 一条管道左边的变量声明（`{{range $k,$v := .X}}` 那两个），去掉前导 $。
//
// 标准库把它存成 []*VariableNode（Ident 已按 . 切好），这里只要第一个标识符；
// 返回空切片表示这一型 range 没有赋值形式（`{{range .X}}`）。
func declNames(pipe *parse.PipeNode) []string {
	if pipe == nil {
		return nil
	}
	out := make([]string, 0, len(pipe.Decl))
	for _, d := range pipe.Decl {
		if d == nil || len(d.Ident) == 0 {
			continue
		}
		out = append(out, strings.TrimPrefix(d.Ident[0], "$"))
	}
	return out
}

// lowerFirstKey 键名「首字母小写」的那一个——render.go 里 upperFirstKey（数据键→模板引用别名）的反向。
//
// 模板侧写的是 `{{.Basic.Name}}`（Go 字段名那一型），而配套数据里的键是小写起步的 JSON 惯例
// （basic.name）。反射那一侧有 json tag 把两者对齐（contract.go 的 jsonKey），而模板推导这一侧
// 只有大写的引用名可读，所以回落到数据侧就按这一条现推：只换首字符，其余原样。
// 非 ASCII 小写起步的（中文键、已小写、数字开头）原样返回，与 upperFirstKey 互为逆。
func lowerFirstKey(k string) string {
	if k == "" {
		return k
	}
	c := k[0]
	if c < 'A' || c > 'Z' {
		return k
	}
	return string(rune(c-'A'+'a')) + k[1:]
}

// finish 把构造期的可变树收成不可变 DocSchema。
func (b *docSchemaBuilder) finish() *DocSchema {
	return &DocSchema{root: freezeShape(b.root), roots: b.topKeys(), ordered: b.orderedKeys(), loose: b.loose}
}

// orderedKeys 顶层键的「模板引用先后」清单：先按第一次被引用的次序，再把没记到的键按字典序补在末尾。
//
// 补那一步是承重的：本方法的取值域必须与 topKeys **键集合完全相同**（只是次序不同）。两处集合不同
// 就意味着某个顶层栏目的产生路径绕开了 noteRootOrder（新增一条挂根字段的路径时最容易漏），
// 于是那一栏在导出件里永远排最后——次序错是小事，「两条出口各有一栏」才是难查的那一类。
func (b *docSchemaBuilder) orderedKeys() []string {
	if b.root == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, k := range b.rootOrder {
		if _, has := b.root.fields[k]; has && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	var rest []string
	for k := range b.root.fields {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func (b *docSchemaBuilder) topKeys() []string {
	if b.root == nil {
		return nil
	}
	out := make([]string, 0, len(b.root.fields))
	for k := range b.root.fields {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// freezeShape 可变 snode → contract.go 那套不可变 shape（Skeleton() 直接复用同包的 skeleton 序列化）。
func freezeShape(n *snode) *shape {
	if n == nil {
		return &shape{kind: shapeObject}
	}
	s := &shape{kind: n.kind}
	switch n.kind {
	case shapeObject:
		keys := make([]string, 0, len(n.fields))
		for k := range n.fields {
			keys = append(keys, k)
		}
		sort.Strings(keys) // 骨架与「可用键清单」的次序定死：同一份模板两次推导必须逐字相同
		for _, k := range keys {
			s.fields = append(s.fields, shapeField{name: k, shape: freezeShape(n.fields[k])})
		}
	case shapeSlice, shapeMap:
		s.elem = freezeShape(n.elem)
		if s.elem == nil {
			s.elem = &shape{kind: shapeString}
		}
	}
	return s
}

// Skeleton 进提示词的那份骨架 JSON（与 Roots/Unfilled 同一份推导结果，不存在两处各说一半）。
//
// 与 contract.go 的 SchemaHelp() 同一套序列化机器（skeleton），差别只在形状的来源：
// 那一份来自结构体反射、这一份来自正在用的那枚模板。
//
// 出来就是**一行**的紧凑 JSON（skeleton 走 json.Marshal，从不缩进）：提示词里那一整段
// 不该吃十几屏缩进，而这里不需要再压一遍——曾有的 CompactSkeleton 是对着一份「多行骨架」
// 写的，实测那份从来就是单行，于是它是一条没有作用的两出口。
func (s *DocSchema) Skeleton() string {
	if s == nil || s.root == nil {
		return "{}"
	}
	return string(skeleton(s.root))
}

// ─────────────────────────────────────────────────────────── JSON Schema 写法
//
// 2026-10-26 用户裁定「每一个 html 模板页对应一个 json schema，每个 json schema 都由 html
// 模板推导而来」。这一枚就是那份 JSON Schema 的**唯一出处**：它是 Skeleton() 那一次推导结果的
// 另一种写法（同一棵 shape 树），不是第二把尺，也没有第二份账。
//
// ⚠ 刻意**不落盘**（不写 <id>.schema.json）：schema 由模板字节现推（带 sha256 缓存，见 DocSchemaOf），
// 「模板」与「数据规则」因此永不脱钩——手改代码、按提示词改、整份覆盖之后，这一格读到的就是
// 新版式那一版规则。落一份文件等于养第二份账：模板一动它就过期，而过期那一版在界面上看起来
// 仍然是真的。

// jsonSchemaDraft 这一份文档的方言。写在文档里是为了让它能被拿去外部校验器直接用，
// 而不是靠「我们这儿的 schema 长这样」这种口头约定。
const jsonSchemaDraft = "https://json-schema.org/draft/2020-12/schema"

// jsNode JSON Schema 里的一个位置。
//
// 字段次序刻意按**人读的次序**排（type 在前、结构在后），不是按 map 的字典序：
// 这一份要原样显示在面板「数据规则」那一页上，"items" 排在 "type" 前面会让人先把结构读一遍
// 才知道这一格是什么。encoding/json 对结构体按声明次序编，这也是这里不住 map[string]any 的理由。
type jsNode struct {
	Type                 string             `json:"type"`
	Description          string             `json:"description,omitempty"`
	Properties           map[string]*jsNode `json:"properties,omitempty"`
	Required             []string           `json:"required,omitempty"`
	Items                *jsNode            `json:"items,omitempty"`
	AdditionalProperties *jsNode            `json:"additionalProperties,omitempty"`
}

// jsDoc 整份文档。同样按人读的次序：方言 → 名字 → 顶层类型 → 有哪些栏 → 哪几栏必写。
type jsDoc struct {
	Schema     string             `json:"$schema"`
	Title      string             `json:"title,omitempty"`
	Type       string             `json:"type"`
	Properties map[string]*jsNode `json:"properties"`
	Required   []string           `json:"required,omitempty"`
}

// JSONSchema 把这份模板推出来的形状写成一份缩进两格的 JSON Schema 文档（title 用模板的显示名）。
//
// 三处刻意不说满：
//  1. **只有顶层那一串栏目进 required**（＝模板引用到的栏目），嵌套字段一律不标。
//     判据是「模板引用过」而不是「必须有内容」：ValidateDocData 只挑结构、不挑缺键，
//     把每一层都标成必填，等于让这份 schema 说一条没人执行的规矩——而读它的人会照它改数据。
//  2. loose（推导期出现过「上下文没建立就走进体里」）时**不写 required**：那样的顶层键清单
//     本身可能就是错的，与 Unfilled() 在同一情形下闭嘴是同一个理由——假告一次，这一格就没人信了。
//  3. 字典层（shapeMap，内置 9 套的 customData 那一型）只给出值的形状并点明「键自由」，
//     不编一列 properties：栏目名是数据侧自己起的，模板读不到它们。
//
// 没有形状（模板一个引用都没有）时返回 "{}"，与 Skeleton() 同一手：空文档不该被读成
// 「这份模板不要任何数据」——那一句由 hasShape 与界面上的空态话来说。
func (s *DocSchema) JSONSchema(title string) string {
	if s == nil || s.root == nil || !s.HasShape() {
		return "{}"
	}
	doc := jsDoc{
		Schema:     jsonSchemaDraft,
		Title:      title,
		Type:       "object",
		Properties: jsProperties(s.root),
	}
	if !s.loose {
		doc.Required = s.Roots()
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		// 形状是自己构造的树，编不坏；真坏了交一份空文档也好过让整个回包变成 500。
		return "{}"
	}
	return string(b)
}

// jsProperties 一层对象形状 → properties 那一格；没有字段时返回 nil（不画空对象）。
//
// 「引用到 .X 但没往里走过」的那一型落 `{"type":"object"}` 而没有 properties：
// 那表示这里是个对象、里头写什么都收，比编一份空 properties 诚实（后者会被读成「这里不许有键」）。
func jsProperties(s *shape) map[string]*jsNode {
	if s == nil || len(s.fields) == 0 {
		return nil
	}
	out := make(map[string]*jsNode, len(s.fields))
	for _, f := range s.fields {
		out[f.name] = jsNodeOf(f.shape)
	}
	return out
}

// jsNodeOf 一枚 shape → JSON Schema 的那一格。自由层（shapeFree）落 `{}`＝「这里什么形状都收」。
func jsNodeOf(s *shape) *jsNode {
	if s == nil {
		return &jsNode{Type: "string"}
	}
	switch s.kind {
	case shapeObject:
		n := &jsNode{Type: "object"}
		if p := jsProperties(s); p != nil {
			n.Properties = p
		}
		return n
	case shapeString:
		return &jsNode{Type: "string"}
	case shapeSlice:
		return &jsNode{Type: "array", Items: jsNodeOf(s.elem)}
	case shapeMap:
		return &jsNode{
			Type:                 "object",
			Description:          "键自由（栏目名由数据自己起），值按下面这一枚形状",
			AdditionalProperties: jsNodeOf(s.elem),
		}
	default:
		return &jsNode{}
	}
}

// Roots 模板引用到的顶层栏目键（字典序）。这一枚是面板「必须写出内容的栏目」那一格的取值域。
func (s *DocSchema) Roots() []string {
	if s == nil {
		return nil
	}
	out := make([]string, len(s.roots))
	copy(out, s.roots)
	return out
}

// OrderedRoots 同一批顶层栏目键，按**模板第一次引用到它们的先后**。
//
// 为什么单开一枚而不是把 Roots 改成这个次序：Roots 的字典序是面板取值域与回执清单的次序
// （「这轮模板要哪些栏目」要能逐字比对，随机次序的账面没法复现），而 Word/PPT 的**正文栏目次序**
// 要的是阅读次序——用户在页面上从上往下读到的那一套。两件事各自需要一个次序，同源不同排。
// 键集合与 Roots 逐字相同（见 orderedKeys 那段），所以换的只有次序，不会多出或漏掉栏目。
func (s *DocSchema) OrderedRoots() []string {
	if s == nil {
		return nil
	}
	out := make([]string, len(s.ordered))
	copy(out, s.ordered)
	return out
}

// Unfilled 模板引用到、而这份数据整根没写的顶层键（字典序）。
//
// 只当提醒用，**不参与判死**（2026-10-25 用户裁定）：调用方把它写进回执与账面，
// 让「这一栏这份版式渲不出东西」在现场看得见，而不是等下游渲出一张缺栏目的页面。
//
// ⚠ loose（推导期出现过「上下文没建立就走进体里」）的模板一律不报：那种模板的顶层键清单本身
// 就可能是错的，在它上面报「缺 xx 栏目」是假告，而假告的代价是用户不再信这条提醒——宁可不报。
// 循环体里带跟踪的相对引用（`{{range .Experience}}{{.Company}}`）**不算 loose**：
// 那一型的落点是确定的，内置 9 套全靠它。
func (s *DocSchema) Unfilled(dataJSON []byte) []string {
	if s == nil || s.loose || len(s.roots) == 0 {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(dataJSON, &obj); err != nil {
		return nil // 解不出对象是闸门的事，不在这里编一条结论
	}
	var out []string
	for _, k := range s.roots {
		raw, has := obj[k]
		if !has || strings.TrimSpace(string(raw)) == "null" {
			out = append(out, k)
		}
	}
	return out
}

// HasShape 推导有没有真推出东西来（模板没有引用、或解析不过 ⇒ false）。
// 调用方据此决定「拿这份骨架」还是「回落反射那份简历骨架」，不要拿空 `{}` 去喂模型。
func (s *DocSchema) HasShape() bool {
	return s != nil && len(s.roots) > 0
}

// ─────────────────────────────────────────────────────────── 对外入口（带缓存）

// docSchemaCache 模板字节 sha256 → 推出来的形状。
//
// 为什么按**内容**而不是按模板 id 缓存：盘上那一份是能被源编辑器改的（2026-10-24 用户裁定
// 「源编辑器可以改出厂件，写回盘上那一份」）。按 id 缓存等于让改了版式的模板继续吃旧骨架——
// 模型照旧骨架写、模板按新版式渲，正是这一族最怕的「静默缺栏目」换了个方向再长出来。
//
// 不做逐出：一枚条目是那棵树推出来的形状（内置 9 套是 20 来枚节点），总量是模板库里模板的枚数。
var docSchemaCache sync.Map

// DocSchemaOf 推出「这份模板要什么样的配套数据」。同一份字节只推一次。
//
// 画布上那两枚节点（模型调用约束 / 渲染并导出）与面板的骨架预览都走这一枚：
// 提示词里的骨架、requireSections 的取值域、回执里「这轮模板要哪些栏目」必须是同一次推导的结果，
// 各推一遍就是三把尺（contract.go 顶部那条同源口径在通用化之后的形状）。
func DocSchemaOf(tplBytes []byte) *DocSchema {
	sum := sha256.Sum256(tplBytes)
	key := hex.EncodeToString(sum[:])
	if v, ok := docSchemaCache.Load(key); ok {
		if s, is := v.(*DocSchema); is {
			return s
		}
	}
	s := walkTemplate(string(tplBytes))
	docSchemaCache.Store(key, s)
	return s
}
