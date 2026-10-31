package impl

// loop session 的工具上下文必须带上 uploads 目录。
//
// 为什么值得一条判据：pdf_to_markdown 靠 ToolContext.ResolveUpload 在工作目录沙箱
// **之外**的 <rootDir>/uploads 里按附件 id 取文件。这道接线漏了不会有任何报错——
// 工具只会回一句「附件不存在」，而症状是「模型说读不到 PDF」，与当年那条链断掉时
// 用户看到的一模一样。线在这里，断点却在这里之外。

import (
	"path/filepath"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/tool"
)

// TestLoopSessionCarriesUploadsDir 画布会话的工具上下文必须指向 <rootDir>/uploads。
func TestLoopSessionCarriesUploadsDir(t *testing.T) {
	root := t.TempDir()
	a := &DefaultAgent{
		config: config.Create(root),
		tools:  tool.CreateDefault(),
		memory: noopMemory{},
	}
	req := &agentsvc.AgentRequest{
		Worker:  &daosvc.Worker{ID: "w1", Name: "uploads-probe"},
		Session: &daosvc.WorkerSession{ID: "s1"},
		Model:   config.ModelConfig{Provider: "mock", Model: "mock", BaseURL: "http://mock/v1"},
		Mode:    "assistant",
	}
	sess, err := a.NewLoopSession(req, agentsvc.NOOP, "s1")
	if err != nil {
		t.Fatalf("NewLoopSession 失败: %v", err)
	}
	defer sess.Close()
	st, ok := sess.(*loopSessionState)
	if !ok {
		t.Fatalf("返回的不是 *loopSessionState：%T", sess)
	}
	want := filepath.Join(root, "work", "uploads")
	if got := st.ctx.UploadsDir(); got != want {
		t.Fatalf("uploads 目录没接上：得到 %q，想要 %q——pdf_to_markdown 将解析不到任何上传附件", got, want)
	}
	// 同一只手必须也把沙箱第二圈交出去：模型 function calling 在 <数据根>/work 之内建文件、
	// 读写文件都算合法（2026-10-27 裁定），没接这一圈时它会退化成「只能碰工作目录」，
	// 症状是模板库里的模板读得到（走 uploads 那条旁路）而 work 下别的东西一律被拒。
	if got, wantRoot := st.ctx.WorkRoot(), filepath.Join(root, "work"); got != wantRoot {
		t.Fatalf("沙箱第二圈没接上：得到 %q，想要 %q", got, wantRoot)
	}
}
