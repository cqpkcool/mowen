package chat

import (
	"sync"
	"testing"
	"time"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// blockedTasks 只替一个方法：把 PendingCount 变成「进了就不出来」，
// 于是测试能站在「评审链正在查库」那一刻，从外面看这把锁举没举着。
type blockedTasks struct {
	daosvc.ITaskDao
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockedTasks) PendingCount(string, string) int {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return 0 // 空队列 → 评审链就此收口
}

// TestReviewChainNeverHoldsInboxLockAcrossDB 查待处理任务数的那一下，不许举着 ib.mu。
//
// 那三行锁里没读过 ib 的任何一个字段（守的是 lease / lastActiveAt / heldDone，都不是这里的），
// 但"多一把锁"不是无害的：数据层是单连接 + 一把 ds.mu，于是 chat 侧的锁排在 DB 锁前面，
// 一条跨层等待链就从这里开始 —— 而 DB 那一头什么时候答回来谁都说不好。
//
// 判据写成行为而不是读源码：查库期间去读一次归属令牌（它要的就是 ib.mu），
// 拿不到答案即红。把锁加回去必然红，不需要谁去盯着注释。
func TestReviewChainNeverHoldsInboxLockAcrossDB(t *testing.T) {
	owner, f, closeFn := newTestOwner(t)
	defer closeFn()
	bt := &blockedTasks{ITaskDao: f.Tasks, entered: make(chan struct{}), release: make(chan struct{})}
	owner.tasks = bt
	mgr := NewChatSessionManager(owner, &SessionOutputBus{}, 1)
	key := keyOf("w1", "s1")
	mgr.getInbox(key) // 先建出 inbox：探针要锁的那个对象必须已经在那儿

	go mgr.runReviewChain(key, "w1", "s1")

	select {
	case <-bt.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("等不到评审链去查待处理任务数")
	}

	probe := make(chan struct{})
	go func() {
		defer close(probe)
		_ = leaseOf(mgr, key)
	}()
	select {
	case <-probe:
	case <-time.After(2 * time.Second):
		close(bt.release)
		t.Fatal("PendingCount 期间 ib.mu 被举着：查库的那一下把会话令牌的读也一起挡了")
	}
	close(bt.release)
}
