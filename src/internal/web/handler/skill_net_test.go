package handler

// URL 安装 / 在线检索的安全闸门与拆包牙齿。只测纯函数，不发真实网络请求。

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func TestAssertPublicURLBlocksLocalAndBadSchemes(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1:8080/api/skills/tree",
		"http://localhost/secret",
		"http://169.254.169.254/latest/meta-data/",
		"http://192.168.1.1/",
		"file:///etc/passwd",
		"ftp://example.com/x",
		"https://metadata.google.internal/",
	} {
		if err := assertPublicURL(raw); err == nil {
			t.Errorf("本地/内网/非法协议地址必须被拒绝: %s", raw)
		}
	}
}

func TestSkillFilesFromPayloadMarkdownAndZip(t *testing.T) {
	got, err := skillFilesFromPayload([]byte("---\nname: demo\n---\n"), "https://example.com/SKILL.md")
	if err != nil {
		t.Fatalf("拆解 SKILL.md 失败: %v", err)
	}
	if string(got["SKILL.md"]) != "---\nname: demo\n---\n" {
		t.Fatalf("单文件回包不对: %v", got)
	}
	if _, err := skillFilesFromPayload(nil, "https://example.com/SKILL.md"); err == nil {
		t.Fatal("空下载必须拒绝")
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range map[string]string{
		"repo-main/skills/pdf/SKILL.md":       "---\nname: pdf\n---\n",
		"repo-main/skills/pdf/scripts/run.py": "print(1)",
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	got, err = skillFilesFromPayload(buf.Bytes(), "https://example.com/skill.zip")
	if err != nil {
		t.Fatalf("拆 zip 失败: %v", err)
	}
	if len(got) != 2 || string(got["repo-main/skills/pdf/SKILL.md"]) == "" {
		t.Fatalf("zip 条目没取全: %v", got)
	}
}

func TestGithubRawURLAndInstallCandidates(t *testing.T) {
	raw := "https://github.com/anthropics/skills/tree/main/skills/pdf"
	got, ok := githubRawURL(raw)
	if !ok {
		t.Fatal("GitHub 仓库页应能转成 raw 地址")
	}
	want := "https://raw.githubusercontent.com/anthropics/skills/main/skills/pdf/SKILL.md"
	if got != want {
		t.Fatalf("raw 地址不对: got=%s want=%s", got, want)
	}
	if c := installCandidates(raw); len(c) != 1 || c[0] != want {
		t.Fatalf("安装候选不对: %v", c)
	}
	if _, ok := githubRawURL("https://example.com/x"); ok {
		t.Fatal("非 GitHub 链接不该转换")
	}
	// skills.sh 技能详情页也要转成一组 raw 候选，而不是把 HTML 当 SKILL.md 装。
	c := installCandidates("https://skills.sh/s/anthropics/skills/pdf")
	if len(c) != 4 {
		t.Fatalf("skills.sh 详情页应给出 4 个候选: %v", c)
	}
	for _, u := range c {
		if !strings.HasPrefix(u, "https://raw.githubusercontent.com/anthropics/skills/") {
			t.Fatalf("候选地址越出预期仓库: %s", u)
		}
	}
}

func TestOnlineSkillURLsValidatesSource(t *testing.T) {
	urls, err := onlineSkillURLs("anthropics/skills", "pdf")
	if err != nil || len(urls) != 4 {
		t.Fatalf("候选 raw 地址不对: %v %v", urls, err)
	}
	if !strings.Contains(urls[0], "/main/skills/pdf/SKILL.md") {
		t.Fatalf("首选候选路径不对: %s", urls[0])
	}
	for _, bad := range []string{"../etc", "anthropics/skills/../x", "http://evil.com"} {
		if _, err := onlineSkillURLs(bad, "pdf"); err == nil {
			t.Errorf("非法仓库必须拒绝: %s", bad)
		}
	}
	if _, err := onlineSkillURLs("anthropics/skills", "../passwd"); err == nil {
		t.Fatal("非法技能 ID 必须拒绝")
	}
}
