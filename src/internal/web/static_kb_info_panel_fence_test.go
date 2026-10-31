package web

// 知识库管理面板「库信息」格 → 集合样例面板这一族的跨语言围栏（2026-10-11）。
//
// 从 static_kb_upload_fence_test.go 分出来：那片已经 996 行，本仓库的单文件上限是 1,000 行
// （repo_size_fence_test.go 的 maxFileLines），再加格子进去会先把那道闸撞红。
//
// 这一族的症状全是「点了什么都没发生」那一档：DOM 嵌套方向、hidden 的写处数量、
// 复位接线，没有一处有编译期或运行期信号。

import (
	"regexp"
	"strings"
	"testing"
)

// jsHTMLLits 按出现顺序取出一段 JS 里的单引号字符串字面量（HTML 工厂就是这些字面的拼接）。
// 整行注释先丢掉：它们不参与拼接，留着会让注释里的引号混进这份 HTML。
func jsHTMLLits(body string) string {
	var kept []string
	for _, ln := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "//") {
			continue
		}
		kept = append(kept, ln)
	}
	rs, sb := []rune(strings.Join(kept, "\n")), strings.Builder{}
	for i := 0; i < len(rs); i++ {
		if rs[i] != '\'' {
			continue
		}
		for i++; i < len(rs) && rs[i] != '\''; i++ {
			if rs[i] == '\\' && i+1 < len(rs) {
				i++
			}
			sb.WriteRune(rs[i])
		}
	}
	return sb.String()
}

// divInterval 把一段 HTML 里的 <div>/</div> 配对成 [开, 闭] 的 token 下标区间。
// 返回每个 div 的属性 token 与其区间；未闭合的记闭 = -1（那种形状本身就要报）。
func divInterval(html string) (attrs []string, open, close []int) {
	var stack []int
	for ti, tok := range regexp.MustCompile(`(?s)<div\b[^>]*>|</div>`).FindAllString(html, -1) {
		if strings.HasPrefix(tok, "</") {
			if len(stack) == 0 {
				continue
			}
			oi := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			close[oi] = ti
			continue
		}
		attrs = append(attrs, tok)
		open = append(open, ti)
		close = append(close, -1)
		stack = append(stack, len(attrs)-1)
	}
	return
}

// divAncestors 数一个 div 真被哪几层包着（区间严格包含它开位置的那些）。
func divAncestors(open, close []int, self int) []int {
	var out []int
	for i := range open {
		if i == self || close[i] < 0 {
			continue
		}
		if open[i] < open[self] && close[i] > open[self] {
			out = append(out, i)
		}
	}
	return out
}

// TestKbInfoSamplePanelIsSiblingOfInfoGrid 「库信息」格里点集合名弹出的那块样例面板，
// 必须与它换面时挂 hidden 的那枚 .kbmp-info **同层**（2026-10-11 用户截图：点集合名整格全黑）。
//
// 换面靠 info.hidden = true，而 CSS 18 的 `.kbmp-info[hidden]{display:none}` 会连着整棵子树
// 一起藏掉。样例面板一旦嵌在里面，「← 返回」也跟着没了影——症状不是「半个面板」而是**全黑**，
// 且用户没有任何出口（只能刷新页面）。这条嵌套方向编译期、运行期都没有信号，只能静态判。
//
// 同时钉复位的三个出口：面板 DOM 是复用的（02b build 命中就原样返回），所以切 Tab、重开面板
// 都必须把 _kbup.qcol 收回去，且那两枚 hidden 只许在 alKbManageColPaint 一处写（两个出口就
// 有一处先漂：这里钉 count==1）。
//
// 2026-10-12 这一族从 02c 搬进 02d（体量围栏：02c 当时 996 行）。外壳 alKbManageShellHTML
// 留在 02c，格子里的那两枚兄弟与换面/复位那三枚函数在 02d —— 所以判据一律拿**两片拼起来**量：
// 「只有一个写处」这件事跨片才成立，各数各的会把「两片各写一处」放行。
func TestKbInfoSamplePanelIsSiblingOfInfoGrid(t *testing.T) {
	shard := readRepoFile(t, kbManageShard) + "\n" + readRepoFile(t, kbColAdminShard)
	body := jsCanvasFn(t, shard, "alKbManageInfoPaneHTML")
	html := jsHTMLLits(body)
	attrs, open, close := divInterval(html)
	find := func(want string) int {
		n, hit := 0, -1
		for i, a := range attrs {
			if strings.Contains(a, want) {
				n++
				hit = i
			}
		}
		if n != 1 {
			t.Fatalf("工厂里带 %s 的 div 有 %d 枚，期望恰好 1 枚：判据没法指向唯一那一层", want, n)
		}
		return hit
	}
	info, col := find(`class="kbmp-info"`), find(`data-kbup-info="colpanel"`)
	if close[info] < 0 || close[col] < 0 {
		t.Fatal("样例面板或库信息格那一层没闭合：本围栏按区间判嵌套，先修形状")
	}
	for _, tc := range []struct {
		name string
		idx  int
	}{
		{".kbmp-info（换面时挂 hidden 的那枚）", info},
		{"[data-kbup-info=colpanel]（样例面板）", col},
	} {
		if got := divAncestors(open, close, tc.idx); len(got) != 0 {
			t.Errorf("%s 不是工厂顶层的兄弟节点，被包在 %v 层 div 里：它一被 .kbmp-info 的 hidden 连坐，整格就全黑",
				tc.name, got)
		}
	}
	if !(open[col] > close[info]) {
		t.Errorf("样例面板没有排在 .kbmp-info 闭合之后（col@%d info 闭@%d）：换面判据会连它一起藏掉", open[col], close[info])
	}
	// 两枚同挂在一格里：pane 那层必须包住工厂返回值，否则「同层」只是两处各摆一份。
	shell := jsCanvasFn(t, shard, "alKbManageShellHTML")
	if !strings.Contains(shell, `data-kbup-pane="info">' + alKbManageInfoPaneHTML() + '</section>`) {
		t.Error("02c 的 pane=\"info\" 不再直接包 alKbManageInfoPaneHTML()：两枚兄弟失去了共同的格子")
	}
	// 两枚 hidden 只有一个写处，且就住在 alKbManageColPaint 里。
	if n := strings.Count(shard, "info.hidden ="); n != 1 {
		t.Errorf("info.hidden = 出现 %d 次，期望 1 次：换面有两个出口就会有一处先漂（症状是切回来还是黑的）", n)
	}
	paint := jsCanvasFn(t, shard, "alKbManageColPaint")
	if !strings.Contains(paint, "info.hidden =") || !strings.Contains(paint, "panel.hidden = !on") {
		t.Error("alKbManageColPaint 不再同时收那两枚 hidden：换面逻辑漏到了别处")
	}
	// 复位出口：切 Tab 与重开面板各调一次 alKbManageColReset，且它只清状态不碰 DOM。
	up := readRepoFile(t, kbUploadShard)
	for _, fn := range []string{"alKbUploadSwitchTab", "alKbUploadOpen", "alKbUploadPaint"} {
		b := jsCanvasFn(t, up, fn)
		want := "alKbManageColReset();"
		if fn == "alKbUploadPaint" {
			want = "alKbManageColPaint();"
		}
		if !strings.Contains(b, want) {
			t.Errorf("02b 的 %s 里没有 %s：DOM 复用下，上一趟点开的集合会一直盖在库信息格上", fn, want)
		}
	}
	if !strings.Contains(shard, "function alKbManageColReset()") {
		t.Error("02c 没有 alKbManageColReset：那三处接线引的是 undefined（症状：面板打不开）")
	}
}
