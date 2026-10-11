package buildmessage

import (
	"strconv"
	"strings"
	"testing"
)

// 本文件锁定 P0-1「工具输出分类型截断」的四条性质：
//   1. 终端/日志类输出保头 + 保尾（尾部是失败原因，绝不能被砍）；
//   2. 切点对齐到整行，不产生半行；
//   3. 代码/文档类工具走保头；
//   4. 任何截断都回传「原始规模」元信息，让模型知道自己看的是残缺版本。
//
// 这四条共同打断根因链 R1：旧 clip() 保头丢尾 → 模型看不到失败原因 → 反复重跑同一条命令。

// firstRunesLocal 只用于失败文案：掐前 n 个 rune，避免整段日志灌进测试输出。
func firstRunesLocal(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// buildLogLines 构造 n 行的日志（每行形如 "line-<i>"，末行为关键错误行）。
func buildLogLines(n int) string {
	var sb strings.Builder
	for i := 0; i < n; i++ {
		sb.WriteString("line-" + strconv.Itoa(i) + "\n")
	}
	sb.WriteString("FATAL: ECONNREFUSED 127.0.0.1:6379\n")
	return sb.String()
}

func TestTruncateMiddle_KeepsHeadAndTail(t *testing.T) {
	s := buildLogLines(200)
	got := TruncateToolOutput(s, 500, ToolTruncateMode("run_terminal_cmd"), 60)
	if !strings.HasPrefix(got, "line-0\n") {
		t.Fatalf("中段截断必须保住头部（命令/开始部分），实际开头=%q", firstRunesLocal(got, 40))
	}
	if !strings.Contains(got, "FATAL: ECONNREFUSED 127.0.0.1:6379") {
		t.Fatalf("中段截断必须保住尾部的失败原因（旧 clip 正是砍掉了它）")
	}
}

func TestTruncateMiddle_WholeLineBoundary(t *testing.T) {
	// 每行等长（"line-NNN\n" = 9 字符），用非 9 倍数的 limit 强制切点落在行中间。
	s := buildLogLines(200)
	got := TruncateToolOutput(s, 500, TruncateMiddle, 60)
	// 省略标记之前的部分必须以换行结尾（头部不半行）
	idx := strings.Index(got, "…[中段已省略")
	if idx < 0 {
		t.Fatalf("缺少中段省略标记")
	}
	if idx > 0 && got[idx-1] != '\n' {
		t.Fatalf("头部切点未对齐整行：省略标记前一字符=%q", got[idx-1])
	}
	// 标记之后的第一个字符必须是一行的开头：即标记块以 \n 结尾且其后紧跟完整行
	after := got[strings.Index(got, "中间为省略部分]")+len("中间为省略部分]"):]
	if !strings.HasPrefix(after, "\nline-") {
		t.Fatalf("尾部切点未对齐整行：标记之后=%q", firstRunesLocal(after, 30))
	}
}

func TestTruncateHead_ForReadFile(t *testing.T) {
	if ToolTruncateMode("read_file") != TruncateHead {
		t.Fatalf("read_file 应走保头（开头是定义与结构）")
	}
	s := buildLogLines(200)
	got := TruncateToolOutput(s, 500, ToolTruncateMode("read_file"), 60)
	if !strings.HasPrefix(got, "line-0\n") {
		t.Fatalf("保头模式必须保留开头")
	}
	if strings.Contains(got, "ECONNREFUSED") {
		t.Fatalf("保头模式应丢掉尾部（工具语义：文档尾部是收尾内容）")
	}
}

func TestTruncateMeta_Reported(t *testing.T) {
	s := buildLogLines(200)
	got := TruncateToolOutput(s, 500, ToolTruncateMode("run_terminal_cmd"), 60)
	if !strings.Contains(got, "原始共") || !strings.Contains(got, "行") {
		t.Fatalf("截断必须回传原始规模元信息，让模型知道看到的是残缺版本：%q", firstRunesLocal(got, 120))
	}
	// 未超限时原样返回（零开销路径）
	if out := TruncateToolOutput("hello", 500, TruncateMiddle, 60); out != "hello" {
		t.Fatalf("未超限必须原样返回，实际=%q", out)
	}
}

// TestTruncateMiddle_RatioZeroFallsBackToHead 配置 ai.agent.toolOutputMiddleRatio=0 时退回纯头部截断。
func TestTruncateMiddle_RatioZeroFallsBackToHead(t *testing.T) {
	s := buildLogLines(200)
	got := TruncateToolOutput(s, 500, TruncateMiddle, 0)
	if strings.Contains(got, "ECONNREFUSED") {
		t.Fatalf("ratio=0 应退回纯头部截断（与旧 clip 同行为）")
	}
	if !strings.Contains(got, "已截断") {
		t.Fatalf("退回路径仍应带截断标记，实际=%q", firstRunesLocal(got, 80))
	}
}
