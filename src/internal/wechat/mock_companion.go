package wechat

import (
	"fmt"
	"sync"
)

// mockClient 内存假数据实现，供单测 / dry-run / 非 Windows 平台使用。
// 它把"客户消息"存在一个可注入的队列里，Send 仅记录不真正发送。
type mockClient struct {
	cfg Config

	mu       sync.Mutex
	inbox    []Message    // 待读取的客户消息
	sent     []SentRecord // 已发送记录（mock 不真正发送）
	statusOk bool
}

// SentRecord 记录一次发送尝试（mock 不真正发送）。
type SentRecord struct {
	PeerID string
	Text   string
	TS     int64
	DryRun bool
}

// NewMockClient 构造 mock companion；cfg 会被补全默认值。
func NewMockClient(cfg Config) *mockClient {
	return &mockClient{cfg: cfg.withDefaults(), statusOk: true}
}

// SetStatus 切换 mock 的就绪状态（测试用）。
func (m *mockClient) SetStatus(ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.statusOk = ok
}

// PushInbox 向 mock 客户消息队列追加一条（测试用），返回分配的 Message。
func (m *mockClient) PushInbox(peerID, peerName, content string) Message {
	return m.pushInbox(peerID, peerName, content, false)
}

// PushInboxGroup 追加一条群消息（测试用），用于验证 adapter 的群消息跳过逻辑。
func (m *mockClient) PushInboxGroup(peerID, peerName, content string) Message {
	return m.pushInbox(peerID, peerName, content, true)
}

func (m *mockClient) pushInbox(peerID, peerName, content string, isGroup bool) Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	msg := Message{
		ID:       fmt.Sprintf("%s-%d-%d", peerID, now().UnixNano(), len(m.inbox)),
		PeerID:   peerID,
		PeerName: peerName,
		Content:  content,
		TS:       now().UnixMilli(),
		IsGroup:  isGroup,
	}
	m.inbox = append(m.inbox, msg)
	return msg
}

// SentRecords 返回 mock 记录的发送（测试断言用）。
func (m *mockClient) SentRecords() []SentRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]SentRecord, len(m.sent))
	copy(cp, m.sent)
	return cp
}

func (m *mockClient) Status() (bool, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.statusOk {
		return true, "mock wechat ready", nil
	}
	return false, "mock wechat not ready", nil
}

func (m *mockClient) ReadNew(sinceTS int64) ([]Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Message, 0)
	for _, msg := range m.inbox {
		if msg.TS > sinceTS {
			out = append(out, msg)
		}
	}
	// 取出后从 inbox 移除，避免重复（adapter 另有幂等记账）
	if len(out) > 0 {
		kept := make([]Message, 0, len(m.inbox))
		for _, msg := range m.inbox {
			if msg.TS <= sinceTS {
				kept = append(kept, msg)
			}
		}
		m.inbox = kept
	}
	return out, nil
}

func (m *mockClient) Send(peerID, text string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.cfg.AutoSend {
		return fmt.Errorf("autoSend 已关闭，跳过发送（peer=%s）", peerID)
	}
	m.sent = append(m.sent, SentRecord{
		PeerID: peerID,
		Text:   text,
		TS:     now().UnixMilli(),
		DryRun: m.cfg.DryRun,
	})
	return nil
}

func (m *mockClient) History(peerID string, n int) ([]Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Message, 0)
	for _, s := range m.sent {
		if s.PeerID == peerID {
			out = append(out, Message{
				ID:      "sent-" + s.PeerID,
				PeerID:  s.PeerID,
				Content: s.Text,
				TS:      s.TS,
				IsGroup: false,
			})
		}
	}
	if n > 0 && len(out) > n {
		out = out[len(out)-n:]
	}
	return out, nil
}
