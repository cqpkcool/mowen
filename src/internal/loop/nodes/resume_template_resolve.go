package nodes

// resume_template_resolve.go：「一格 theme 字符串 → 那一份模板字节」的唯一一处解析。
//
// 为什么必须有这一处：节点弹窗里的「模板」分类（2026-10-21 从画布工具栏搬进节点里）列的是
// 「内置 9 套 ∪ 数据根 template/ 里已上传的那些」这一整棵树，而 workConfig 只存一格 theme。
// 配置层（modelConstraintCfgOf / templateRenderCfgOf）只拿到 *LoopNode，看不到工作目录，
// 所以「这个 id 此刻还读不读得到」在那一层判不了，只能留到执行那一刻。
// 两枚节点（模型调用约束 / 模板渲染）各写一遍就会漂成两把尺：面板上同一行，
// 约束节点落盘成功、渲染节点报死。所以解析只有一份，两枚都调它。
//
// 回落口径沿用本族铁律（见两份 *_config.go 顶部）：解不出来不判死，回落缺省主题并把原值点名回账面。
//（缺省主题 classic 固定在库根、动不得，就是为了让这一条回落永远读得到——见 render/tree.go 口径 4。）
// 一句话理由：静默换模板会被读成「我选的那套没生效＝模板坏了」，而出声的回落至少让人知道这一轮用的是哪份。
// 「面板里还列着、盘上那份已被删掉」正是这一档最常见的形状——重问一次模型救不回来，
// 但换一份能用的模板并把话说明白，这一轮照常出成果。

import (
	"errors"
	"strings"

	"github.com/mowen/mowen-go/src/internal/template/render"
)

// resumeTemplate 解析出来的一份模板：字节 + 给人看的出处。
type resumeTemplate struct {
	// ID 生效的模板 id（内置 id，或用户上传模板的文件名主干）。
	ID string
	// Name 给人看的名字：内置那 9 套有中文名，用户模板没有另外的显示名，就是它的 id。
	Name string
	// Bytes 模板字节，直接交给 render.RenderBytes 或原样落盘。
	Bytes []byte
	// Source 出处短语，进判定通道与节点明细：「内置主题 swiss（瑞士）」/「用户模板 my-tpl」。
	Source string
	// FallbackFrom 非空＝入参那个 id 没解开、这里回落了，值是被放弃的原值（账面与产出靠它点名）。
	FallbackFrom string
}

// resumeLibraryDir 全局简历模板库目录：**与面板上传落盘处同一只手**解出来的那一处
// （render.ResumeLibraryBase(DataRoot) = <数据根>/template/）。
//
// 为什么这里不能顺手用 workerWorkspaceDir 的结果：那是「这一个员工的工作目录」，
// 用它去解模板库就回到「每个员工一份库」那条旧账上——面板把新增模板存进全局库（数据根下），
// 节点却去 <工作区>/<员工>/template/ 里找，选中了也读不到，
// 而内置那 9 套对哪个员工都一视同仁，新增的也该一视同仁（2026-10-24 存储改址）。
//
// DataRoot 为空一律报错：按 WorkspaceRoot 去推、或按进程 cwd 猜，都是 #64 消掉的第二套目录货币。
func resumeLibraryDir(ctx *NodeContext) (string, error) {
	if ctx == nil || strings.TrimSpace(ctx.DataRoot) == "" {
		return "", errors.New("没有可用的数据根（DataRoot 为空），无法确定全局简历模板库的位置")
	}
	return render.ResumeLibraryBase(ctx.DataRoot), nil
}

// resolveResumeTemplate 把一格 theme 解成这一轮真正用的模板。
//
// baseDir 必须是**全局简历模板库的基目录**（resumeLibraryDir 的结果，即数据根），不是产物落盘的
// 工作目录：用户上传的模板在它的 template/ 里，且与面板上传那一路解析出的必须是同一处——
// 两处不同就会变成一条「面板里看得见、节点里读不到」的静默失败。
// 产物落盘仍归 workerWorkspaceDir，两件事各走各的目录。
//
// 两条出路按顺序取第一条成立的：选中的那一份（内置或用户上传，同一条读法，见 readResumeTemplate）
// → 缺省主题（并把原值留在 FallbackFrom）。
// 只有回落的那一份也读不到时才返回 error（那时连库根那套 classic 都不在，交一份空字节不如报死）。
func resolveResumeTemplate(baseDir, raw string) (resumeTemplate, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		id = mcDefaultTheme
	}
	tpl, firstErr := readResumeTemplate(baseDir, id)
	if firstErr == nil {
		return tpl, nil
	}
	if id == mcDefaultTheme {
		return resumeTemplate{}, errors.New("简历模板读不到：" + id + "：" + firstErr.Error())
	}
	fb, err := readResumeTemplate(baseDir, mcDefaultTheme)
	if err != nil {
		return resumeTemplate{}, errors.New("简历模板读不到：" + id + "（" + firstErr.Error() +
			"），而缺省主题 " + mcDefaultTheme + " 也读不出来：" + err.Error())
	}
	fb.FallbackFrom = id
	return fb, nil
}

// readResumeTemplate 按 id 直接读那一份模板，不做任何回落：库里那一棵 template/ 树就是唯一出处，
// 出厂那 9 份与用户上传的走同一条读法（render.TemplateBytes 自己负责防目录穿越，
// 并在库根那一份出厂件没落盘时先补齐再读）。
// 找的是**全局库**（全体员工共享那一份），不是某一个员工工作目录下的库。
// baseDir 为空一律报错：没有数据根就没有模板库，按进程 cwd 去猜一个 template/
// 是 #64 消掉的那套第二目录货币，不能长回来。
func readResumeTemplate(baseDir, id string) (resumeTemplate, error) {
	b, err := render.TemplateBytes(baseDir, id)
	if err != nil {
		return resumeTemplate{}, err
	}
	// 出厂身份只看库根那一层（与树上那一行的判据同一把尺）：子目录里一份叫 classic 的是用户自己的东西。
	if !strings.Contains(id, "/") && render.IsBuiltin(id) {
		name := render.BuiltinName(id)
		return resumeTemplate{ID: id, Name: name, Bytes: b, Source: "内置主题 " + id + "（" + name + "）"}, nil
	}
	return resumeTemplate{ID: id, Name: id, Bytes: b, Source: "用户模板 " + id}, nil
}
