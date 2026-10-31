package common

// rootlayout_fence_test.go：数据根一级清单（rootlayout.go）的围栏。
//
// 这张表是**手写**的，所以它唯一的失效方式不是编译错误，而是「表与实际脱节还一片绿」：
// 宿主把目录改名了、往 work 圈里多塞了一棵、或者把常量偷偷换成别的字面量——四种都不会让
// 任何一条既有测试变红。下面六格各自堵一条，判据全部现读源码/现算，不留传说。
//
// 一格都不许改成「读表自证」（比如拿 RootLayout() 比 RootLayout()）：那只会永远绿。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// allRootCategories 分类的取值域。写死成一枚清单而不是「非空就行」：
// 新增一枚没人用的分类、或把某条目改成拼错的分类名（"日志 " 多个空格），都得红。
var allRootCategories = []RootCategory{
	CatUserConfig, CatArtifact, CatStaging, CatLog, CatState, CatEngineExe, CatEngineData,
}

// TestRootLayoutEntriesAreWellFormed 每一行自己的形状：名字能用、分类在取值域内、有落点就对得上表。
func TestRootLayoutEntriesAreWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for i, e := range rootEntries {
		if e.Name == "" {
			t.Errorf("第 %d 行名字为空", i)
		}
		if strings.ContainsAny(e.Name, `/\`) || filepath.IsAbs(e.Name) {
			t.Errorf("%q 不是一级条目名（带路径分隔符＝把形状写进了清单）", e.Name)
		}
		if strings.HasPrefix(e.Name, ".") {
			t.Errorf("%q 以点开头：清单里不许登记隐藏条目", e.Name)
		}
		if seen[e.Name] {
			t.Errorf("%q 在清单上出现两次", e.Name)
		}
		seen[e.Name] = true
		if strings.TrimSpace(e.Owner) == "" {
			t.Errorf("%q 没写归属人（Owner）：这张表就成了无主传说", e.Name)
		}
		ok := false
		for _, c := range allRootCategories {
			if e.Category == c {
				ok = true
			}
		}
		if !ok {
			t.Errorf("%q 的分类 %q 不在取值域内", e.Name, e.Category)
		}
		if e.File != "" && e.Site == "" {
			t.Errorf("%q 登记了宿主文件 %s 却没写 Site：没有可对表的源码段", e.Name, e.File)
		}
		if e.File == "" && e.Site != "" {
			t.Errorf("%q 没登记宿主文件却写着 Site %q", e.Name, e.Site)
		}
	}
}

// TestRootLayoutConstantValuesArePinned 每枚名字常量的**值**逐字钉住。
//
// 判据不吃 rootEntries（那行本身就是被检查对象），只吃常量与字面量：把 DBFileName 改成
// "worker.sqlite" 这种「值漂了、形状没漂」的改动，除这一格外没人抓。
func TestRootLayoutConstantValuesArePinned(t *testing.T) {
	cases := []struct {
		got  string
		want string
	}{
		{UserConfigFileName, "config.properties"},
		{McpDirName, "mcp"},
		{SkillsDirName, "skills"},
		{WorkspaceDirName, "workspace"},
		{WorkDirName, "work"},
		{DBFileName, "worker.db"},
		{ShadowDirName, "shadow"},
		{KbRefineDirName, "kb-refine"},
		{ModelsDirName, "models"},
		{OnnxRuntimeDirName, "onnxruntime"},
		{BrowserShellDirName, "chrome-headless-shell-win64"},
		{QdrantDirName, "qdrant"},
		{InstanceLockName, "instance.lock"},
		{InstanceInfoName, "instance.info"},
		{WindowFileName, "desktop-window.json"},
		{TrayProfileName, "tray-profile-main"},
		{logDirName, "log"},
		{debugDirName, "debug"},
		{TempDirName, "temp"},
		{TemplateDirName, "template"},
		{UploadsDirName, "uploads"},
		{TempAgentLoopDirName, "tempagentloop"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("常量值漂了：得到 %q，想要 %q", c.got, c.want)
		}
	}
}

// TestRootLayoutSitesHitOwnerSourceOnce 清单里每一行的 Site 必须在宿主源码里逐字命中**一次**。
//
// 两个方向一起判：
//   - Linked=true ⇒ Site 必须引用 common. 这一段，且**不许**再手写那枚字面量（名字归一的证据）；
//   - Linked=false ⇒ Site 必须写着字面量（外部包/供应商定的名字，表不许漂成传说）。
//
// 命中数≠1 也算红：改名之后旧 Site 消失（0 次），或有人复制了一行（2 次）都会被抓。
func TestRootLayoutSitesHitOwnerSourceOnce(t *testing.T) {
	root := srcRoot(t)
	for _, e := range rootEntries {
		if e.File == "" {
			continue // 名字定义在本包自己手里，由上一格钉值
		}
		p := filepath.Join(root, "internal", filepath.FromSlash(e.File))
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("%q 的宿主文件读不出来 %s：%v", e.Name, p, err)
			continue
		}
		src := strings.ReplaceAll(string(raw), "\r\n", "\n")
		hits := strings.Count(src, e.Site)
		if hits != 1 {
			t.Errorf("%q 登记的 Site 在 %s 里命中 %d 次（要 1 次）：%q", e.Name, e.File, hits, e.Site)
			continue
		}
		if e.Linked {
			if !strings.Contains(e.Site, "common.") {
				t.Errorf("%q 标了已回链，Site 却没引用本清单：%q", e.Name, e.Site)
			}
			if strings.Contains(e.Site, `"`+e.Name+`"`) {
				t.Errorf("%q 已回链却还手写着字面量：%q", e.Name, e.Site)
			}
		} else if !strings.Contains(e.Site, `"`+e.Name+`"`) {
			t.Errorf("%q 标了外部落点，Site 里却没有那枚字面量：%q", e.Name, e.Site)
		}
	}
}

// TestRootLayoutDoesNotRegisterWorkCircleChildren 一级清单与 work 圈内部形状不许互相混。
//
// 把 temp/template/uploads 登记成数据根一级条目，等于给盘上**还没搬家**的老根发通行证
// （老根第一层正躺着这三枚，本应被 WARN 出来）。反过来 work 必须在一级清单里。
func TestRootLayoutDoesNotRegisterWorkCircleChildren(t *testing.T) {
	// 四枚旧名字在本文件里写死，不引用常量：这条判据问的就是「一级清单不许把它们收进来」，
	// 跟着产品侧的常量走会变成同义反复（改名时两边一起漂，谁也抓不到）。
	for _, child := range []string{"temp", "template", "uploads", "tempagentloop"} {
		for _, n := range RootEntryNames() {
			if n == child {
				t.Errorf("%q 是 work 圈的二级条目，却登记在数据根一级清单里", child)
			}
		}
	}
	found := false
	for _, n := range RootEntryNames() {
		if n == WorkDirName {
			found = true
		}
	}
	if !found {
		t.Errorf("work 本身没登记在一级清单上：沙箱第 2 圈在表上不存在，WARN 会把它报成垃圾")
	}
}

// TestWorkCircleExcludesDatabaseAndUserConfig 业务库与用户配置必须在 work 圈**外**。
//
// 这一格管的是安全边界，不是整洁：worker.db 里存着 API 密钥，而 work 整枚是文件工具沙箱
// 的第二圈（模型能读）。谁「顺手把 db 也搬进 work」，清单和这条判据必须一起红。
func TestWorkCircleExcludesDatabaseAndUserConfig(t *testing.T) {
	for _, forbidden := range []string{DBFileName, UserConfigFileName} {
		for _, child := range []string{TempDirName, TemplateDirName, UploadsDirName, TempAgentLoopDirName} {
			if child == forbidden {
				t.Errorf("%q 被塞进了 work 圈（沙箱第二圈）：里面有密钥/用户配置，模型不该读得到", forbidden)
			}
		}
	}
	if cat, ok := RootCategoryOf(DBFileName); !ok || cat != CatState {
		t.Errorf("worker.db 的分类=%q ok=%v，想要 %q", cat, ok, CatState)
	}
}

// TestUnknownRootEntriesCatchesDebris 正负对照：今天盘上真长过的那 15 枚必须全过，
// 而实测清掉的 5 枚垃圾必须被点名（少一条对照，判据就会「谁都拦」而照样绿）。
func TestUnknownRootEntriesCatchesDebris(t *testing.T) {
	clean := []string{
		"chrome-headless-shell-win64", "config.properties", "desktop-window.json",
		"instance.info", "instance.lock", "kb-refine", "log", "mcp", "models",
		"onnxruntime", "qdrant", "shadow", "skills", "worker.db", "workspace", "work",
	}
	if got := UnknownRootEntries(clean); len(got) != 0 {
		t.Errorf("今天数据根的干净名单被判成未登记：%q", got)
	}
	debris := []string{"bindprobe", "pdfcache", "wt1.json", "wt2.json", "wtnode.txt"}
	got := UnknownRootEntries(debris)
	if len(got) != len(debris) {
		t.Fatalf("五枚探针残留只抓到 %d 枚：%q", len(got), got)
	}
	for i, n := range got {
		if n != debris[i] {
			t.Errorf("第 %d 枚未登记条目=%q，想要=%q（名单要按输入顺序报，日志才对得上盘）", i, n, debris[i])
		}
	}
	// SQLite 的伴生文件与原子写的伴生 .tmp 必须照旧报出来：判据是逐字比名字，
	// 改成前缀/包含匹配（"worker.db" 是 "worker.db-wal" 的前缀）就会把它们放过，
	// 而带 .db 的邻居正是数据根上最多的一类。
	if k := len(UnknownRootEntries([]string{"worker.db-wal", "worker.db-shm", "config.properties.tmp"})); k != 3 {
		t.Errorf("伴生邻居被前缀匹配放过了，只报 %d 枚，想要 3 枚", k)
	}
	// 陈旧形状也要报出来：老根第一层躺着 work 圈的三棵，搬迁前它们**不该**被清单放过。
	if k := len(UnknownRootEntries([]string{"temp", "template", "uploads"})); k != 3 {
		t.Errorf("未搬迁的老根（第一层直接是 temp/template/uploads）只报了 %d 枚，想要 3 枚", k)
	}
	// 空白、"."、".." 不是条目，混进名单会让 WARN 报出个句点。
	if got := UnknownRootEntries([]string{"", " ", ".", ".."}); len(got) != 0 {
		t.Errorf("空白/点号被判成未登记条目：%q", got)
	}
	// 逐字比较：名带空格的残留（以及一枚叫 " work " 的伪公共工作目录）不许被 Trim 成合法。
	if got := UnknownRootEntries([]string{" bindprobe ", " work "}); len(got) != 2 ||
		got[0] != " bindprobe " || got[1] != " work " {
		t.Errorf("名带空格的条目被放过或报告时丢了空白：%q", got)
	}
}

// TestUnregisteredWarningTextNamesEntries WARN 文案的形状：只报名字与条数，不许出现删除建议。
func TestUnregisteredWarningTextNamesEntries(t *testing.T) {
	if msg := UnregisteredWarning([]string{"bindprobe", "pdfcache"}); msg == "" {
		t.Fatal("两枚未登记条目却没生成文案：启动时不会有任何人知道")
	} else {
		for _, need := range []string{"bindprobe", "pdfcache", "2"} {
			if !strings.Contains(msg, need) {
				t.Errorf("WARN 文案里少了 %q：%s", need, msg)
			}
		}
		for _, ban := range []string{"删除", "清理", "rm", "RemoveAll"} {
			if strings.Contains(msg, ban) {
				t.Errorf("WARN 文案里出现了 %q（只报告、不打扫）：%s", ban, msg)
			}
		}
	}
	if msg := UnregisteredWarning([]string{"work", "log", "mcp"}); msg != "" {
		t.Errorf("全登记的名单生成了文案：%s", msg)
	}
	if msg := UnregisteredWarning(nil); msg != "" {
		t.Errorf("空名单生成了文案：%s", msg)
	}
}
