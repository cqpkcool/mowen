package web

// 原生确认框围栏。
//
// 裁定出处：2026-10-23 用户「凡是点确认都换成页面内的 confirmDialog」，不再弹浏览器那扇
// 系统白底窗。这一条必须用判据钉而不是靠人记住，因为**上一轮就是靠人数数的、数漏了**：
// 按 `!confirm(` 去数得到 6 处，换完复扫还剩两处——那两处写成 `window.confirm(`，
// 前缀不同就躲过了同一条 grep（02d 那一对 Qdrant 删除口）。同一类裁定被一种字符串形状切开，
// 正是围栏该站的地方。
//
// 覆盖范围：三份会往浏览器里送 JS 的产物——app.js、agentloop.js、index.html（那两片有内联
// <script>）。style.css 不参与。
//
// 为什么主框架那五处登记成例外而不是直接判红：它们各自住在一层**比对话框更高**的覆盖区里
//（.fullscreen-modal 9999 / .modal.region 121 / .qdrant-panel 120，而 confirmDialog 的遮罩当时是
// body 层的 .modal z 50）。原地换过去不会报错，只会画出一扇压在面板底下、看不见也点不着的
// 确认窗——比原生那扇更坏。理由逐条写在 nativeConfirmExempt 里，且条目失效（改掉或数变了）会判红，
// 不许这张表只增不减。
//
// ⚠ 2026-10-28 那一档天花板落地了（.modal.dialog-overlay，判据见 static_dialog_ceiling_fence_test.go），
// 「换过去会看不见」这个前提**已经不成立**。这五处今天仍留着，只是因为「换不换」还没等到用户的话，
// 不再是层序拦路——所以下面每条 why 写的是它当初为什么进这张表，而不是它现在还换不了。
//
// 上面那句「看不见」是量出来的，不是推的（2026-10-23，`bash scratch/confirmz/probe.sh`，
// 判据是 elementFromPoint 回问对话框 .modal-box 的几何中点被谁接住；七档逐条：
// 裸页 / 画布弹窗（同为 z 50、确认框后 append）两档 visible=true，
// z 120 / 121 / 122 / 123 / 9999 五档全部 visible=false，命中点落在宿主自己的子节点上）。
// 顺带量出两条**既有**的坏（当天没修，只登记在这里当证据）：13b-role-preset-maint.js:346
// 的 deleteRolePreset 从 z 121 那张列表里点、14-model-table-config.js:96 的 deleteModelRow
// 从 z 122 那张值表里点，两处的 confirmDialog 那时就已经压在各自宿主底下——页面上按「删除」
// 没有可见反应，正是这一形状。后者 2026-10-28 被用户截图报了出来，同一天随天花板一起修掉。

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// nativeConfirmRe 抓原生 confirm 的调用点，两种写法一起抓：
// 裸 `confirm(` 与成员式 `window.confirm(`（`.` 不是单词字符，所以同一条规则覆盖）。
// `confirmDialog(` 天生不会被命中——"confirm" 后面跟的是 "Dialog" 而不是 "("。
var nativeConfirmRe = regexp.MustCompile(`(^|[^A-Za-z0-9_$])confirm\(`)

// nativeConfirmBan 必须为零的产物目录（相对本包目录）。
var nativeConfirmBan = []string{"static/split/agentloop.js", "static/split/index.html"}

// nativeConfirmRegisterDir 主框架那份产物：命中集合必须与下面这张登记表逐条相等。
const nativeConfirmRegisterDir = "static/split/app.js"

// nativeConfirmEntry 登记表一条：文件名 → 处数 + 为什么还没换（换成会怎样）。
type nativeConfirmEntry struct {
	count int
	why   string
}

// nativeConfirmExempt 已知未修的原生确认框。按文件名计（不写行号——行号会随任何一次改动漂，
// 体量围栏那条「不写具体行数」的教训同样适用于这里）。
// 每条 why 说的是**当初进表的原因**（各自宿主压过了对话框那层 z 50 的遮罩）。那道层序已经
// 在 2026-10-28 被 .modal.dialog-overlay 收掉，所以这五处现在换得动——留着只等用户那句话。
var nativeConfirmExempt = map[string]nativeConfirmEntry{
	"08-files-trace.js":      {1, "关闭文件弹窗：宿主 #fileModal 是 .fullscreen-modal（z 9999），当初对话框只有 50，换过去会压在窗底看不见"},
	"08f-doc-edit.js":        {1, "版式回退/重做：同一张 #fileModal（z 9999），同上"},
	"12e-qdrant-admin.js":    {2, "删集合 / 批量删向量点：.qdrant-panel 是 z 120，当初压过对话框的 z 50"},
	"16e-scheduled-tasks.js": {1, "删定时任务：那张窗是 .modal.region（z 121），当初压过对话框的 z 50"},
}

// scanNativeConfirm 返回一段源码里原生 confirm 的**出现次数**与逐条落点（行号:行内容，只用于点名）。
// 按出现次数而非按行计：一行两枚（三元里各写一处）也是两处要换两处，登记表里那句「处数」得对得上。
func scanNativeConfirm(src string) (int, []string) {
	var hits []string
	n := 0
	for i, line := range strings.Split(src, "\n") {
		c := len(nativeConfirmRe.FindAllStringIndex(line, -1))
		if c == 0 {
			continue
		}
		n += c
		hits = append(hits, strconv.Itoa(i+1)+": "+strings.TrimSpace(line))
	}
	return n, hits
}

// readShardDir 把一个目录下的分片按文件名升序读回来（文件名 → 正文）。
// 目录读不到直接 Fatal：空集上的「一条都没有」是永真，围栏就此失明。
func readShardDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	names, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取分片目录 %s 失败：%v", dir, err)
	}
	var files []string
	for _, e := range names {
		if e.IsDir() {
			continue
		}
		files = append(files, e.Name())
	}
	if len(files) == 0 {
		t.Fatalf("分片目录 %s 一个文件都没有——围栏无从可数，判为失明", dir)
	}
	sort.Strings(files)
	out := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatalf("读取 %s/%s 失败：%v", dir, f, err)
		}
		out[f] = lf(string(b))
	}
	return out
}

// TestNativeConfirmBannedTargets 画布侧两份产物里原生 confirm 必须为零。
//
// 先做正反对照再谈判决：这条判据的零点如果落在「正则根本不认这两种写法」上，测试会一路绿，
// 屏幕上则是一排系统窗。所以同一段逻辑先自证会咬——裸调用咬一次、window. 前缀咬一次、
// confirmDialog 一次都不许咬。
func TestNativeConfirmBannedTargets(t *testing.T) {
	if n, hits := scanNativeConfirm("if (!confirm('x')) return;"); n != 1 {
		t.Fatalf("自检：裸 confirm( 应当命中 1，实际 %d（%v）——判据失明", n, hits)
	}
	if n, hits := scanNativeConfirm("if (!window.confirm('x')) return;"); n != 1 {
		t.Fatalf("自检：window.confirm( 应当命中 1，实际 %d（%v）——上一轮就是漏在这一种写法上", n, hits)
	}
	if n, hits := scanNativeConfirm("return confirmDialog('x').then(function (ok) {});"); n != 0 {
		t.Fatalf("自检：confirmDialog( 不应命中，实际 %d（%v）——会把整类替换误判成没换", n, hits)
	}

	// 拿真实产物文本再咬一次：上面三段夹具只证明正则认这两种写法，不证明「扫真文件」这条路
	// 走得通（路径拼错、读到空串都会让零点变成永真）。这里取 02d 那份正文、把第一枚
	// confirmDialog( 在内存里改回 window.confirm(，命中数必须从 0 变 1。
	// 判据是**相对**的（基线 + 1），所以另一路会话往那片里加减调用点也不会误报。
	shard02d := readRepoFile(t, "static/split/agentloop.js/02d-kb-collection-admin.js")
	base, _ := scanNativeConfirm(shard02d)
	if base != 0 {
		t.Fatalf("自检：02d 基线命中应当为 0，实际 %d——上面那条禁令此刻就不成立", base)
	}
	mut := strings.Replace(shard02d, "confirmDialog(", "window.confirm(", 1)
	if mut == shard02d {
		t.Fatal("自检：02d 里找不到 confirmDialog(，无从造变异体——这一族是不是整片没了？")
	}
	if n, hits := scanNativeConfirm(mut); n != 1 {
		t.Fatalf("自检：把一枚 confirmDialog( 改回 window.confirm( 应当命中 1，实际 %d（%v）", n, hits)
	}

	for _, dir := range nativeConfirmBan {
		for name, src := range readShardDir(t, dir) {
			if n, hits := scanNativeConfirm(src); n > 0 {
				t.Errorf("%s/%s 里有 %d 处原生 confirm，这一族必须走页面内 confirmDialog：%v", dir, name, n, hits)
			}
		}
	}
}

// TestNativeConfirmAppJSMatchesRegister 主框架命中的集合必须与登记表逐条相等（两个方向都判）。
//
// 只判「不超过」会放行两件事：有人偷偷多加一处、以及有人修好了却不删条目让这张表变成死档。
// 所以文件名集合要相等、每个文件名的处数也要相等。
func TestNativeConfirmAppJSMatchesRegister(t *testing.T) {
	got := map[string][]string{}
	gotCount := map[string]int{}
	for name, src := range readShardDir(t, nativeConfirmRegisterDir) {
		if n, hits := scanNativeConfirm(src); n > 0 {
			got[name] = hits
			gotCount[name] = n
		}
	}
	for name, ent := range nativeConfirmExempt {
		if gotCount[name] != ent.count {
			t.Errorf("登记表说 %s 有 %d 处原生 confirm（原因：%s），实际 %d 处 %v——改完请删条目，多出来请换成 confirmDialog",
				name, ent.count, ent.why, gotCount[name], got[name])
		}
	}
	for name, n := range gotCount {
		if _, ok := nativeConfirmExempt[name]; !ok {
			t.Errorf("%s 冒出 %d 处未登记的原生 confirm：%v——换成 confirmDialog；若那层窗确实压过对话框，先加条目写清层级理由", name, n, got[name])
		}
	}
}
