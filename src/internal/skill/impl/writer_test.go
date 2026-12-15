package impl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/skill/model"
)

// 写侧安全与往返的牙齿：可视化编辑器落盘全经这一层，越界写穿与 frontmatter 失真
// 是会静默毁掉用户技能的两种坏法，必须钉住。

func TestSafePathRejectsTraversal(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "tmp", "skills-root")
	bad := []string{
		"../evil/SKILL.md",
		"a/../../evil/SKILL.md",
		"/etc/passwd",
		"",
		"   ",
	}
	for _, rel := range bad {
		if got, err := safePath(root, rel); err == nil {
			t.Errorf("safePath(%q) 竟然放行 → %s（越界写穿）", rel, got)
		}
	}
	good, err := safePath(root, "design/pdf-extract/SKILL.md")
	if err != nil {
		t.Fatalf("safePath 正常路径被拒: %v", err)
	}
	if !withinRoot(good, root) {
		t.Errorf("safePath 产物 %s 不在根 %s 内", good, root)
	}
}

func TestResolveEditableOnlyWritableRoot(t *testing.T) {
	writable := filepath.Join(string(filepath.Separator), "tmp", "skills")
	other := filepath.Join(string(filepath.Separator), "tmp", "workspace", ".mowen", "skills")
	roots := []string{writable, other}
	inWritable := filepath.Join(writable, "foo", "SKILL.md")
	if got, err := ResolveEditable(inWritable, roots, writable); err != nil || got != inWritable {
		t.Errorf("可写根内技能应放行: got=%s err=%v", got, err)
	}
	// 只读来源：在 roots 内但不在 writableRoot → 拒绝编辑
	inOther := filepath.Join(other, "bar", "SKILL.md")
	if _, err := ResolveEditable(inOther, roots, writable); err == nil {
		t.Error("只读目录里的技能被放行编辑（应拒绝）")
	}
	// 完全在 roots 外 → 拒绝
	if _, err := ResolveEditable(filepath.Join(string(filepath.Separator), "etc", "SKILL.md"), roots, writable); err == nil {
		t.Error("roots 外的路径被放行编辑（写穿风险）")
	}
	// 非 SKILL.md → 拒绝
	if _, err := ResolveEditable(filepath.Join(writable, "foo", "notes.md"), roots, writable); err == nil {
		t.Error("非 SKILL.md 文件被放行编辑")
	}
}

func TestResolveReadableAllowsReadOnlySources(t *testing.T) {
	writable := filepath.Join(string(filepath.Separator), "tmp", "skills")
	other := filepath.Join(string(filepath.Separator), "tmp", "workspace", ".mowen", "skills")
	roots := []string{writable, other}
	// 可写根 → writable=true
	inWritable := filepath.Join(writable, "foo", "SKILL.md")
	if got, w, err := ResolveReadable(inWritable, roots, writable); err != nil || !w || got != inWritable {
		t.Errorf("可写根内技能应放行且可写: got=%s w=%v err=%v", got, w, err)
	}
	// 只读根 → 放行查看但 writable=false
	inOther := filepath.Join(other, "bar", "SKILL.md")
	if got, w, err := ResolveReadable(inOther, roots, writable); err != nil || w || got != inOther {
		t.Errorf("只读根内技能应放行查看但不可写: got=%s w=%v err=%v", got, w, err)
	}
	// 相对路径按可写根解析
	if got, w, err := ResolveReadable("foo/SKILL.md", roots, writable); err != nil || !w || got != inWritable {
		t.Errorf("相对路径应落在可写根: got=%s w=%v err=%v", got, w, err)
	}
	// roots 外 → 拒绝
	if _, _, err := ResolveReadable(filepath.Join(string(filepath.Separator), "etc", "SKILL.md"), roots, writable); err == nil {
		t.Error("roots 外的路径被放行查看")
	}
}

func TestSerializeParseRoundTrip(t *testing.T) {
	info := &model.SkillInfo{
		Name: "pdf-extract", DisplayName: "PDF 提取", Description: "从 PDF 里抽正文，带行号。\n第二行说明。",
		ShortDescription: "抽 PDF", Author: "tester", ArgumentHint: "file path", WhenToUse: "用户要读 PDF 时",
		Examples:               []string{"extract a.pdf", "读取 b.pdf 第 3 页"},
		UserInvocable:          true,
		DisableModelInvocation: true,
		Body:                   "# 指令\n\n用 $ARGUMENTS 做提取。\n",
	}
	text := Serialize(info)
	got, err := ParseContent(text, "pdf-extract/SKILL.md", model.ScopeLocal, MaxNameLen, MaxDescLen)
	if err != nil {
		t.Fatalf("Serialize 产物解析失败: %v\n---SKILL.md---\n%s", err, text)
	}
	// name 规范化为 slug，displayName 回读原名
	if got.Name != "pdf-extract" {
		t.Errorf("name 往返丢了: got=%q", got.Name)
	}
	if got.DisplayName != "PDF 提取" {
		t.Errorf("displayName 往返丢了: got=%q", got.DisplayName)
	}
	if got.Description != info.Description {
		t.Errorf("description 往返失真: got=%q want=%q", got.Description, info.Description)
	}
	if got.ShortDescription != info.ShortDescription || got.Author != info.Author {
		t.Errorf("metadata 往返丢了: short=%q author=%q", got.ShortDescription, got.Author)
	}
	if got.ArgumentHint != info.ArgumentHint || got.WhenToUse != info.WhenToUse {
		t.Errorf("hint/when 往返丢了: hint=%q when=%q", got.ArgumentHint, got.WhenToUse)
	}
	if !got.UserInvocable || !got.DisableModelInvocation {
		t.Errorf("bool 往返丢了: user=%v disable=%v", got.UserInvocable, got.DisableModelInvocation)
	}
	if len(got.Examples) != 2 || got.Examples[0] != info.Examples[0] || got.Examples[1] != info.Examples[1] {
		t.Errorf("examples 往返失真: %#v", got.Examples)
	}
	if strings.TrimSpace(got.Body) != strings.TrimSpace(info.Body) {
		t.Errorf("body 往返失真: got=%q", got.Body)
	}
}

func TestCreateAndDeleteSkill(t *testing.T) {
	tmp := t.TempDir()
	writable := filepath.Join(tmp, "skills")
	abs, info, err := CreateSkill(writable, "design/tools", "My Cool Skill", "", MaxNameLen, MaxDescLen)
	if err != nil {
		t.Fatalf("CreateSkill 失败: %v", err)
	}
	if _, statErr := os.Stat(abs); statErr != nil {
		t.Fatalf("新建的 SKILL.md 不落盘: %v", statErr)
	}
	if !strings.Contains(filepath.ToSlash(abs), "design/tools/my-cool-skill/SKILL.md") {
		t.Errorf("落盘路径不对: %s", abs)
	}
	if info == nil || info.Name != "my-cool-skill" {
		t.Errorf("新建返回的 info 不对: %#v", info)
	}
	// 重名拒绝
	if _, _, err := CreateSkill(writable, "design/tools", "My Cool Skill", "", MaxNameLen, MaxDescLen); err == nil {
		t.Error("重名技能被放行（应拒绝）")
	}
	// 删除 + 清理空目录
	if err := DeleteSource(abs, writable); err != nil {
		t.Fatalf("DeleteSource 失败: %v", err)
	}
	if _, statErr := os.Stat(abs); !os.IsNotExist(statErr) {
		t.Errorf("删除后文件还在: %v", statErr)
	}
	parent := filepath.Dir(abs)
	if _, statErr := os.Stat(parent); !os.IsNotExist(statErr) {
		t.Errorf("空目录未被清理: %s (%v)", parent, statErr)
	}
}
