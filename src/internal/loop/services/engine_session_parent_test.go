package services_test

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// 会话父行建不出来时引擎必须拒绝开跑，而不是带着一个库里根本没有的会话把画布跑完。
//
// 旧形态是全程静默的：Ensure 把外键失败吞成 nil，于是这一轮运行从来不会留下任何消息记录
// （记忆层对「父会话行不存在」是记一条 Warn 就跳过），而调用方看到的是一次成功。
//
// 两条用例分别钉两处传播点：手动运行那条路上 newSession 与 startRun 会连着确认同一个会话，
// 各是一道闸 —— 只让第一次 Ensure 失败，才分得清漏掉的是哪一道（否则另一道会替它兜住，
// 变异验证里撤掉任一处都照样绿）。

// TestEngineRefusesRunWhenNewSessionFails 引擎自己新建运行会话这条路（不带 chatSessionID）。
func TestEngineRefusesRunWhenNewSessionFails(t *testing.T) {
	h := newAutoSeedHarness(t, func(h *autoSeedHarness) {
		h.sessions = &fakeSessions{
			ensureErr: common.ErrNotFound("workers 行不存在: w-autoseed"), failFirst: true}
	})
	defer h.close()

	run, err := h.eng.RunForWorker(h.wid, "任务", "", services.RunOptions{})
	if err == nil {
		t.Fatalf("会话行没建出来却报了成功（run=%+v）", run)
	}
	if run != nil {
		t.Fatalf("拒绝开跑时不该再回一个 run 对象：%+v", run)
	}
	if code := common.ErrCode(err); code != common.CodeNotFound {
		t.Fatalf("错误码 = %s，期望 %s（病因要点明是父行缺失）：%v", code, common.CodeNotFound, err)
	}
}

// TestEngineRefusesRunWhenReusedSessionFails 复用聊天会话这条路（带 chatSessionID）：
// 这条只有一个确认点，失败要一直传到 RunForWorker 的返回值上。
func TestEngineRefusesRunWhenReusedSessionFails(t *testing.T) {
	h := newAutoSeedHarness(t, func(h *autoSeedHarness) {
		h.sessions = &fakeSessions{
			ensureErr: common.ErrNotFound("workers 行不存在: w-autoseed")}
	})
	defer h.close()

	run, err := h.eng.RunForWorker(h.wid, "任务", "s-chat", services.RunOptions{})
	if err == nil {
		t.Fatalf("复用的会话行建不出来却报了成功（run=%+v）", run)
	}
	if code := common.ErrCode(err); code != common.CodeNotFound {
		t.Fatalf("错误码 = %s，期望 %s：%v", code, common.CodeNotFound, err)
	}
}
