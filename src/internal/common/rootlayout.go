package common

// rootlayout.go：数据根（`<exe 目录>/.mowen`）下面**一级条目**的名字清单、分类与登记表。
//
// 为什么要这张表（2026-10-27 用户裁定「把 .mowen 下的目录好好重新规划一下」，
// 选定范围＝清垃圾 + 名字归一 + 根清单围栏，**不改任何产品路径形状**）：
// 数据根是 gitignore 掉的运行期目录，盘上长成什么样没有任何文档或迁移脚本管得着。
// 于是每一枚探针残留（本次实测清掉的五枚：bindprobe/、pdfcache/、wt1.json、wt2.json、
// wtnode.txt）都和真产出混在同一层里，肉眼分不出「这轮跑完该留什么」。这张表把判据写死：
// **名字不在清单上＝不是本产品建的**，启动时 WARN 出声（只报名字，绝不删盘上任何东西）。
//
// 名字归一的边界（刻意不做的那一半，逐条理由写在这里，别再被当成漏改）：
//   - 数据根**自己的**名字 .mowen 不在清单里（清单记的是它的子条目）。它仍由 config 与
//     htmlprint 两份同值的 defaultRootName/dataRootName 把住——那是另一条已存在的同值围栏，
//     且 app 那边的打包围栏用正则读那两行的**字面量形状**；换成回链本清单会先打断那条围栏，
//     而判据一点没变强。
//   - 表里 Linked=false 的条目**不回链本清单**：宿主包要么根本不依赖 common
//     （instancelock / desktop / engine/onnx / kb/gemma / kb/qdrant / tray），
//     要么那枚名字由外部供应商决定（chrome-headless-shell-win64 是 Chrome for Testing
//     那个 zip 的根目录名，改名要连着改打包脚本）。给它们加一条 common 依赖换不到任何
//     判据变强，所以清单只**记账**，由 rootlayout_fence_test.go 去读宿主源码里那行声明
//     逐字对表——宿主把名字改掉而不改这张表，代价是一条红测试。
//   - work 圈里的三棵（temp/template/uploads）是**二级**条目，不进一级表（产品侧那份
//     旧名清单住在 config.legacyWorkNames，搬迁只读它）。把沙箱圈的内部形状登记成数据根
//     一级条目，会让盘上还没搬家的老根（根下直接躺着 temp/）看起来合法——那正是要 WARN
//     出来的陈旧形状，所以 rootlayout_fence_test.go 拿**本地字面量**判这条，不跟着常量走。

import (
	"strconv"
	"strings"
)

// RootCategory 数据根一级条目的分类。取值域只有下面七枚，每枚都至少被一个条目用到。
//
// 分类不是为了好看，是为了回答「这东西能不能删」：暂存用完即走，用户配置/产出/状态
// 删了就是用户数据丢失，引擎程序改名要连着改打包脚本。值直接进启动日志，
// 所以不再给它们另写一层 String() 映射（多一层映射＝多一处改了没人抓的地方）。
type RootCategory string

// 七枚分类，取值域就是这七枚。
const (
	CatUserConfig RootCategory = "用户配置" // 用户会手改的：config.properties、mcp、skills
	CatArtifact   RootCategory = "产出"   // 跑出来的东西：workspace、shadow 副本、kb-refine
	CatStaging    RootCategory = "暂存"   // 用完即走：work（temp/template/uploads 住在它下面）
	CatLog        RootCategory = "日志"   // log、debug
	CatState      RootCategory = "状态"   // 进程与库的现场：worker.db、instance.*、窗口几何、托盘画像
	CatEngineExe  RootCategory = "引擎程序" // 外部可执行体：onnxruntime、headless shell、qdrant
	CatEngineData RootCategory = "引擎数据" // 引擎要读的大文件：models
)

// 数据根一级条目的名字常量。**只有名字**，不含父路径：拼不拼、拼到谁下面由各宿主自己决定，
// 这次改动明确不许动路径形状（打包脚本、实例锁、e2e 禁名清单都按现形状读盘）。
const (
	UserConfigFileName  = "config.properties"           // 用户配置那份 .properties
	McpDirName          = "mcp"                         // MCP 服务器配置目录
	SkillsDirName       = "skills"                      // 技能包解压目录
	WorkspaceDirName    = "workspace"                   // 员工工作目录＝沙箱第 1 圈
	ApplyPilotDirName   = "applypilot"                  // AI 求职员工档案与招聘看板配置（candidate.json / boards.json）
	DBFileName          = "worker.db"                   // 业务库 SQLite
	ShadowDirName       = "shadow"                      // git 快照用的影子副本树
	KbRefineDirName     = "kb-refine"                   // 知识库精炼的中间产物
	ModelsDirName       = "models"                      // 引擎模型文件
	OnnxRuntimeDirName  = "onnxruntime"                 // ONNX 运行库
	BrowserShellDirName = "chrome-headless-shell-win64" // 捆绑的头less shell（名字由那个 zip 决定）
	QdrantDirName       = "qdrant"                      // 捆绑的本地 Qdrant
	InstanceLockName    = "instance.lock"               // 数据根互斥锁
	InstanceInfoName    = "instance.info"               // 锁持有者身份（Windows 区间锁挡住读，故另存一份）
	WindowFileName      = "desktop-window.json"         // 桌面窗口位置与尺寸
	TrayProfileName     = "tray-profile-main"           // 托盘那张浏览器用户画像目录
	logDirName          = "log"                         // 服务日志目录（只有本包写它，故不导出）
	debugDirName        = "debug"                       // 调试事件目录（同上）

	// TempDirName / TemplateDirName / UploadsDirName / TempAgentLoopDirName 是 work 下面的
	// **二级**条目（不进一级清单），但 config（搬迁旧名清单）、render（模板库落点）与 temp.go
	// （绑定建目录）三处都要逐字引用，所以导出成公共常量而不是各写一遍字面量——
	// 同值分散三处正是 uploads 那批的老病。
	TempDirName     = "temp"
	TemplateDirName = "template"
	UploadsDirName  = "uploads"
	// TempAgentLoopDirName 模板整理那条 agent 循环的会话目录（一趟一份档案，见
	// template/tplsession）：成功即删、失败留着待启动清扫。它同样是 work 圈的二级条目，
	// 所以文件工具沙箱不必为它多认一圈——模型读得到它，这一点写在 tplsession 的口径 3。
	TempAgentLoopDirName = "tempagentloop"
)

// RootEntry 数据根一级条目的一行：叫什么、算哪类、谁建的、名字写在源码哪一行。
//
// Owner 是**人话职责**（文件名单独放 File 字段，这样移动文件不会改判据）；Site 是那行源码里
// 逐字出现的一段（相对该文件唯一命中一次），围栏按它去宿主源码对表，命中数不对就红——
// 「登记表写着真话但没人对表」正是 temp 那一批已经烧过的坑。
type RootEntry struct {
	Name     string       // 盘上那一枚的名字，逐字
	Category RootCategory // 分类，取值域见上面七枚
	Owner    string       // 谁在写它（一句话职责）
	File     string       // 宿主源文件，相对 src/internal；空＝名字就定义在本包（无外部落点可对表）
	Site     string       // File 里必须逐字命中一次的那段源码；File 非空时不得为空
	Linked   bool         // 宿主是否已回链本清单的常量（true 要求 Site 引用 common.，false 要求它写着字面量）
}

// rootEntries 数据根一级清单。**这张表就是「这轮跑完盘上该有什么」的唯一出处**。
//
// Linked=false 的五行是刻意保留的外部落点：宿主包不依赖 common，或者那枚名字由外部供应商决定
// （chrome-headless-shell-win64 就是那个 zip 的根目录名）。理由写在文件头「名字归一的边界」。
var rootEntries = []RootEntry{
	{Name: UserConfigFileName, Category: CatUserConfig, Owner: "读用户配置、写回用户配置",
		File: "config/aimgmt.go", Site: "const userFileName = common.UserConfigFileName", Linked: true},
	{Name: McpDirName, Category: CatUserConfig, Owner: "MCP 服务器的配置落盘处",
		File: "config/aimgmt.go", Site: "filepath.Join(c.rootDir, common.McpDirName)", Linked: true},
	{Name: SkillsDirName, Category: CatUserConfig, Owner: "技能包解压出来的目录",
		File: "config/aimgmt.go", Site: "filepath.Join(c.rootDir, common.SkillsDirName)", Linked: true},
	{Name: WorkspaceDirName, Category: CatArtifact, Owner: "员工工作目录＝文件工具沙箱第 1 圈",
		File: "config/aimgmt.go", Site: "filepath.Join(c.rootDir, common.WorkspaceDirName)", Linked: true},
	{Name: ApplyPilotDirName, Category: CatUserConfig, Owner: "AI 求职员工档案与招聘看板配置（candidate.json / boards.json）",
		File: "web/factory.go", Site: "filepath.Join(d.Config.RootDir(), common.ApplyPilotDirName, \"boards.json\")", Linked: true},
	{Name: DBFileName, Category: CatState, Owner: "业务库 SQLite（刻意留在 work 圈外：里面有 API 密钥）",
		File: "config/aimgmt.go", Site: "filepath.Join(c.rootDir, common.DBFileName)", Linked: true},
	{Name: WorkDirName, Category: CatStaging, Owner: "temp/template/uploads 的共同父目录＝沙箱第 2 圈",
		File: "", Site: "", Linked: true},
	{Name: ShadowDirName, Category: CatArtifact, Owner: "git 撤销用的影子副本树",
		File: "filesnap/filesnap.go", Site: "filepath.Join(s.shadowRoot, common.ShadowDirName, hex.EncodeToString(sum[:]))", Linked: true},
	{Name: KbRefineDirName, Category: CatArtifact, Owner: "知识库精炼的中间产物",
		File: "kb/refine.go", Site: "filepath.Join(dataRoot, common.KbRefineDirName)", Linked: true},
	{Name: ModelsDirName, Category: CatEngineData, Owner: "向量/OCR 模型文件（gemma 与 onnx 两条发现链都找它）",
		File: "kb/gemma/paths.go", Site: `candidate := filepath.Join(cur, ".mowen", "models", modelSubdir)`, Linked: false},
	{Name: OnnxRuntimeDirName, Category: CatEngineExe, Owner: "onnxruntime.dll 所在的运行库",
		File: "engine/onnx/ort_setup.go", Site: `filepath.Join(filepath.Dir(dir), "onnxruntime", "lib", "onnxruntime.dll")`, Linked: false},
	{Name: BrowserShellDirName, Category: CatEngineExe, Owner: "捆绑的 Chrome for Testing 头less shell",
		File: "htmlprint/discover.go", Site: `const bundledShellDir = "chrome-headless-shell-win64"`, Linked: false},
	{Name: QdrantDirName, Category: CatEngineExe, Owner: "捆绑的本地 Qdrant",
		File: "kb/qdrant/local.go", Site: `localSubdir = "qdrant"`, Linked: false},
	{Name: InstanceLockName, Category: CatState, Owner: "数据根互斥锁",
		File: "instancelock/instancelock.go", Site: `LockFileName = "instance.lock"`, Linked: false},
	{Name: InstanceInfoName, Category: CatState, Owner: "锁持有者身份",
		File: "instancelock/instancelock.go", Site: `InfoFileName = "instance.info"`, Linked: false},
	{Name: WindowFileName, Category: CatState, Owner: "桌面窗口位置与尺寸",
		File: "desktop/geometry.go", Site: `return rootDir + string(os.PathSeparator) + "desktop-window.json"`, Linked: false},
	{Name: TrayProfileName, Category: CatState, Owner: "托盘页面的浏览器用户画像目录",
		File: "tray/browser.go", Site: `return filepath.Join(rootDir, "tray-profile-main")`, Linked: false},
	{Name: logDirName, Category: CatLog, Owner: "服务日志 server.log 所在目录", File: "", Site: "", Linked: true},
	{Name: debugDirName, Category: CatLog, Owner: "调试事件 JSONL 所在目录", File: "", Site: "", Linked: true},
}

// RootLayout 一级清单的只读副本（围栏与启动 WARN 都读它，别拿到外部去改）。
func RootLayout() []RootEntry {
	out := make([]RootEntry, len(rootEntries))
	copy(out, rootEntries)
	return out
}

// RootCategoryOf 某枚名字的登记分类；没登记返回 ("", false)。
//
// 只按**逐字**名字查，不做前缀或大小写宽松：这条判据吃的是「盘上那枚目录/文件叫什么」，
// 宽松匹配会把 worker.db-wal、Config.properties 这类邻居一起放进来，WARN 就再也不响了。
func RootCategoryOf(name string) (RootCategory, bool) {
	for _, e := range rootEntries {
		if e.Name == name {
			return e.Category, true
		}
	}
	return "", false
}

// UnknownRootEntries 从盘上读到的一级条目名单里，挑出**清单没登记**的那几枚。
//
// 纯函数、不碰盘（调用方负责 ReadDir 并把条目名抽成 []string）：判据要能在临时目录里
// 离线钉住，也得能拿今天的真实名单做正负对照。判据只判「这枚名字在不在表上」，
// 名单逐字比较、只在整枚都是空白时跳过：把首尾空白 Trim 掉再比，会让名带空格的残留，
// 以及一枚叫 " work " 的伪公共工作目录，被判成合法条目。"." 与 ".." 也滤掉：它们不是条目，
// 混进名单会让 WARN 报名字报出个句点。没命中时返回 nil（不是空切片），调用方按长度判声。
func UnknownRootEntries(names []string) []string {
	var unknown []string
	for _, n := range names {
		if strings.TrimSpace(n) == "" || n == "." || n == ".." {
			continue
		}
		if _, ok := RootCategoryOf(n); !ok {
			unknown = append(unknown, n)
		}
	}
	return unknown
}

// UnregisteredWarning 给数据根下未登记的一级条目拼一句 WARN 文案；全登记时返回空串。
//
// 调用方（config 装配）拿到空串就不出声。文案里**只报名字**，绝不写「可以删」也不拼父路径：
// 日志会被整段复制进工单，一句删除建议会变成真的用户数据丢失，而名字才是排查需要的全部信息。
func UnregisteredWarning(names []string) string {
	unknown := UnknownRootEntries(names)
	if len(unknown) == 0 {
		return ""
	}
	return "数据根里有 " + strconv.Itoa(len(unknown)) + " 枚一级条目不在清单上（只报告，不删）: " + strings.Join(unknown, "、")
}

// RootEntryNames 清单上全部一级名字（围栏拿它判「一级表不许混进二级条目」）。
func RootEntryNames() []string {
	out := make([]string, 0, len(rootEntries))
	for _, e := range rootEntries {
		out = append(out, e.Name)
	}
	return out
}
