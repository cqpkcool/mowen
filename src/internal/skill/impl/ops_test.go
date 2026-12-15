package impl

// 右键菜单写侧动作的牙齿：父目录换算、目录建删、改名/副本必须同步改 frontmatter name、
// 安装包的外层目录剥离与越界拒绝。全部只用 t.TempDir()，不碰真实技能目录。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRelDirUnderRoot(t *testing.T) {
	root := t.TempDir()
	if got, err := RelDirUnderRoot(root, ""); err != nil || got != "" {
		t.Fatalf("空父目录应解析为技能根本身: got=%q err=%v", got, err)
	}
	nested := filepath.Join(root, "a", "b")
	if got, err := RelDirUnderRoot(root, nested); err != nil || got != "a/b" {
		t.Fatalf("嵌套父目录应解析为斜杠相对路径: got=%q err=%v", got, err)
	}
	if _, err := RelDirUnderRoot(root, "a/b"); err == nil {
		t.Fatal("相对父目录必须拒绝")
	}
	outside := filepath.Join(filepath.Dir(root), "elsewhere")
	if _, err := RelDirUnderRoot(root, outside); err == nil {
		t.Fatal("根外父目录必须拒绝")
	}
}

func TestMkdirAndDeleteSkillDir(t *testing.T) {
	root := t.TempDir()
	abs, err := MkdirSkill(root, "a/b")
	if err != nil {
		t.Fatalf("建多级目录失败: %v", err)
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		t.Fatalf("目录没落盘: %v", err)
	}
	if _, err := MkdirSkill(root, ""); err == nil {
		t.Fatal("空目录名必须拒绝")
	}
	if err := DeleteSkillDir(root, root); err == nil {
		t.Fatal("技能根本身不允许删除")
	}
	if err := DeleteSkillDir(abs, root); err != nil {
		t.Fatalf("删除子目录失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "a", "b")); !os.IsNotExist(err) {
		t.Fatalf("子目录没被删掉: %v", err)
	}
}

func TestRevealDirOfSkillFileUsesParent(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "demo", "SKILL.md")
	if err := WriteSource(file, "---\nname: demo\n---\n\nhello\n"); err != nil {
		t.Fatalf("准备 SKILL.md 失败: %v", err)
	}
	got, err := RevealDir(file, []string{root})
	if err != nil {
		t.Fatalf("定位文件所在目录失败: %v", err)
	}
	if got != filepath.Join(root, "demo") {
		t.Fatalf("应打开文件所在目录，实际: %s", got)
	}
	if got, err := RevealDir(root, []string{root}); err != nil || got != root {
		t.Fatalf("目录本身应直接返回: got=%s err=%v", got, err)
	}
	if _, err := RevealDir(filepath.Join(filepath.Dir(root), "nope"), []string{root}); err == nil {
		t.Fatal("根外路径必须拒绝")
	}
}

func TestRenameAndCopyRewriteFrontmatterName(t *testing.T) {
	root := t.TempDir()
	abs, _, err := CreateSkill(root, "", "demo", "", MaxNameLen, MaxDescLen)
	if err != nil {
		t.Fatalf("准备技能失败: %v", err)
	}
	renamed, _, err := RenameEntry(abs, "renamed-one", root, MaxNameLen, MaxDescLen)
	if err != nil {
		t.Fatalf("重命名失败: %v", err)
	}
	b, err := os.ReadFile(renamed)
	if err != nil {
		t.Fatalf("读取改名后源码失败: %v", err)
	}
	if !strings.Contains(string(b), "name: \"renamed-one\"") {
		t.Fatalf("改名未同步 frontmatter: %s", string(b))
	}
	if _, err := os.Stat(filepath.Join(root, "demo")); !os.IsNotExist(err) {
		t.Fatalf("旧目录仍在: %v", err)
	}
	copied, _, err := CopySkill(renamed, "copied-one", root, "", MaxNameLen, MaxDescLen)
	if err != nil {
		t.Fatalf("复制技能失败: %v", err)
	}
	b, err = os.ReadFile(copied)
	if err != nil {
		t.Fatalf("读取副本失败: %v", err)
	}
	if !strings.Contains(string(b), "name: \"copied-one\"") {
		t.Fatalf("副本未同步 frontmatter: %s", string(b))
	}
}

func TestNormalizeSkillFilesStripsOuterPrefix(t *testing.T) {
	files := map[string][]byte{
		"repo-main/skills/pdf/SKILL.md":       []byte("---\nname: pdf\n---\n"),
		"repo-main/skills/pdf/scripts/run.py": []byte("print(1)"),
		"repo-main/skills/docx/SKILL.md":      []byte("other"),
	}
	norm, err := normalizeSkillFiles(files)
	if err != nil {
		t.Fatalf("剥外层目录失败: %v", err)
	}
	if _, ok := norm["SKILL.md"]; !ok {
		t.Fatal("SKILL.md 没被提到技能根")
	}
	if _, ok := norm["scripts/run.py"]; !ok {
		t.Fatal("附属脚本没保留")
	}
	if len(norm) != 2 {
		t.Fatalf("应只装最浅那份技能，实际 %d 个文件: %v", len(norm), norm)
	}
	bad := map[string][]byte{"../escape/SKILL.md": []byte("x")}
	if _, err := normalizeSkillFiles(bad); err == nil {
		t.Fatal("含 .. 的条目必须拒绝")
	}
}

func TestInstallSkillFilesWritesAttachments(t *testing.T) {
	root := t.TempDir()
	files := map[string][]byte{
		"SKILL.md":        []byte("---\nname: pdf\ndescription: demo\n---\n\nbody\n"),
		"scripts/run.py":  []byte("print(1)"),
		"references/a.md": []byte("ref"),
	}
	res, err := InstallSkillFiles(root, "team", "", files, false, MaxNameLen, MaxDescLen)
	if err != nil {
		t.Fatalf("安装失败: %v", err)
	}
	if res.Info == nil || res.Info.Name != "pdf" {
		t.Fatalf("安装后解析结果不对: %+v", res.Info)
	}
	for _, rel := range []string{"SKILL.md", "scripts/run.py", "references/a.md"} {
		p := filepath.Join(root, "team", "pdf", filepath.FromSlash(rel))
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("附属文件没落盘 %s: %v", rel, err)
		}
	}
	if _, err := InstallSkillFiles(root, "team", "", files, false, MaxNameLen, MaxDescLen); err == nil {
		t.Fatal("未勾选覆盖时同名技能必须拒绝")
	}
}
