package config

// 本文件钉的是**启动清扫的接线形状**：暂存根与会话根各扫一遍，两本账分两条日志，
// 而且必须排在「公共工作目录真绑出来了」那一条腿里。
//
// 为什么只能读源码钉，行为测试钉不住：
//   1. 清扫只在有残留时才打日志，夹具里新建的根永远没有残留 ⇒ 跑起来什么也不发生，全绿；
//   2. 把清扫挪进 else（绑定失败那条腿）照样编译通过，而绑定失败时那两棵根本来就不存在；
//   3. 真机上的后果是**永久堆积** —— 用户裁定「失败保留待清扫」，收尸人只有这一处，
//      少了这一句或接错那条腿，`work/tempagentloop` 会一直长，没有任何东西会红。
// 所以判据必须落在源码上，且要读**剥掉注释的那一份**：
// 同族在 M2 那格（见 aimgmt_ready_line_test.go 里 codeOfNoComments 的说明）登记过同一个坑 ——
// 整句删掉再把原话抄进紧邻的注释，读原文的围栏照样看得见那四个字。

import (
	"strings"
	"testing"
)

// sweepBranchBody 交出「绑定成功」那条腿的源码切片：从 BindWorkRoot(...); err == nil { 之后
// 的那枚左花括号起，到配对上的右花括号止（字符串字面量里的花括号不计）。
//
// 定位串找不到就当场 Fatalf：那意味着有人改了这条腿的写法（比如把 err == nil 反过来），
// 而这条围栏要的正是「只有这一条腿会清扫」——空集上恒真等于没钉。
func sweepBranchBody(t *testing.T, src string) string {
	t.Helper()
	const marker = "common.BindWorkRoot(c.rootDir); err == nil {"
	i := strings.Index(src, marker)
	if i < 0 {
		t.Fatal("装配里找不到「common.BindWorkRoot(c.rootDir); err == nil {」这一条腿：" +
			"清扫的归属判据失去出处（改写法要连本围栏一起改）")
	}
	open := i + len(marker) - 1
	depth, inStr, quote := 0, false, byte(0)
	for k := open; k < len(src); k++ {
		ch := src[k]
		if inStr {
			// 转义符让下一个字符照常落在字面量里（Go 的 \ 在两种引号内都成立）。
			if ch == '\\' {
				k++
				continue
			}
			if ch == quote {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"', '`':
			inStr, quote = true, ch
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[open+1 : k]
			}
		}
	}
	t.Fatal("「绑定成功」那条腿认不出收尾花括号")
	return ""
}

// TestSweepsWiredInsideBindSuccessBranch 两棵根的清扫都必须排在绑定成功那条腿里，各一条、各点各的根。
func TestSweepsWiredInsideBindSuccessBranch(t *testing.T) {
	src := codeOfNoComments(t, "aimgmt.go")
	body := functionBody(t, src, "func NewAiManagementConfig(rootDir string) ConfigService {")
	branch := sweepBranchBody(t, body)
	compact := strings.Join(strings.Fields(branch), "")

	for _, want := range []string{"common.SweepTempRoot()", "common.SweepAgentLoopTemp()"} {
		c := strings.Count(branch, want)
		if c != 1 {
			t.Errorf("绑定成功那条腿里 %s 出现 %d 次，想要 1 次（0 次＝这一棵没人收尸，永久堆积）", want, c)
		}
		// 整条装配里也只许一次：往别处再补一刀，日志就会按轮次重复。
		if all := strings.Count(body, want); all != 1 {
			t.Errorf("装配全程 %s 出现 %d 次，想要 1 次", want, all)
		}
	}

	// 两本账必须分两条日志、各点各的根。判据按「调用之后紧跟的那段」切：
	// 只查整段包含这两个串的话，把两条日志的文案对调（会话那棵报成暂存根）照样绿。
	tempAt := strings.Index(compact, "common.SweepTempRoot()")
	loopAt := strings.Index(compact, "common.SweepAgentLoopTemp()")
	// 空集上不许恒真：上面两格已经判红，这里只是别把「找不到」切成一次 panic。
	if tempAt < 0 || loopAt < 0 {
		t.Fatalf("绑定成功那条腿里取不到这两枚调用（暂存=%d 会话=%d），分段判据失去出处", tempAt, loopAt)
	}
	if tempAt > loopAt {
		t.Error("会话根排到了暂存根之前：与台账口径不符（先扫上一轮那棵，再扫这一族）")
		tempAt, loopAt = loopAt, tempAt
	}
	segTemp := compact[tempAt:loopAt]
	segLoop := compact[loopAt:]
	if !strings.Contains(segTemp, `"暂存目录启动清扫："+p`) {
		t.Errorf("暂存那本账不再报绑定返回的那枚根 p：日志会指错目录。片段=%s", segTemp)
	}
	if !strings.Contains(segLoop, `"会话目录启动清扫："+common.AgentLoopTempRoot()`) {
		t.Errorf("会话那本账不再点名会话根：合成一条或指错根，出事时看不出收的是哪一棵。片段=%s", segLoop)
	}

	// 两条日志都只在真收到东西时才打：去掉 `n > 0` 就是每轮启动刷两条空清扫。
	for _, seg := range []string{segTemp, segLoop} {
		if !strings.Contains(seg, "serr==nil&&n>0") {
			t.Error("清扫日志不再看残留条数（缺 serr == nil && n > 0）：每轮启动都会刷两条空账")
		}
	}
}

// TestSweepOrderAfterBindAndBeforeUserFileLoad 清扫必须排在绑定之后、用户文件加载之前。
//
// 排在绑定之前＝扫的是还没落地的路径（中枢未绑时会话根回落到系统临时目录那棵，扫了也没用）；
// 这一条是对上一格的补充：上一格只圈定了「在哪条腿里」，本格钉的是「这条腿内部的先后」。
func TestSweepOrderAfterBindAndBeforeUserFileLoad(t *testing.T) {
	src := codeOfNoComments(t, "aimgmt.go")
	body := functionBody(t, src, "func NewAiManagementConfig(rootDir string) ConfigService {")
	bind := strings.Index(body, "common.BindWorkRoot(c.rootDir)")
	temp := strings.Index(body, "common.SweepTempRoot()")
	loop := strings.Index(body, "common.SweepAgentLoopTemp()")
	seed := strings.Index(body, "c.seedUserFileIfAbsent()")
	if bind < 0 || temp < 0 || loop < 0 || seed < 0 {
		t.Fatalf("装配里少了其中一句（绑定=%d 暂存=%d 会话=%d 加载用户文件=%d）", bind, temp, loop, seed)
	}
	if bind > temp || bind > loop {
		t.Errorf("清扫排到了绑定之前（绑定=%d，暂存=%d，会话=%d）：中枢还没落地，扫的是回落那棵死根", bind, temp, loop)
	}
	if loop > seed {
		t.Errorf("会话清扫排到了加载用户文件之后（%d > %d）：就绪播报会先于清扫日志，读日志的人看不到本轮收了什么", loop, seed)
	}
}
