// Package instancelock 保证同一个数据根目录同时只有一个服务端进程在写。
//
// 数据库是单文件 SQLite（worker.db + WAL），两个进程同时打开它会互踩：两边都跑
// 开机对账（ResumeAll 会把 pending 任务续跑）、两边都往同一张表里写 run 状态，
// 表现是任务「莫名重复执行」和半截事务。桌面安装之后这条尤其容易撞上——用户
// 找不到窗口就会再点一次图标。
//
// 锁加在操作系统打开的文件句柄上（Windows LockFileEx / unix flock），进程无论
// 怎么死（panic、kill、断电）都由内核回收，因此不是「写个 pid 文件再看 pid
// 活没活」那种会留下永久残留的朴素做法。
//
// 身份另存一份 instance.info：Windows 的字节区间锁会连**别的句柄读取被锁区间**
// 一起拒绝（实测第二个实例 os.ReadFile 拿到「another process has locked a portion
// of the file」），所以锁文件本身必须保持不参与读写，否则最需要说清「去开哪个
// 地址」的那一刻恰好读不到地址。
package instancelock

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	// LockFileName 是加锁用的空文件，放在数据根目录下（与 worker.db 同目录）。
	LockFileName = "instance.lock"
	// InfoFileName 是持有者身份，供抢不到锁的那个实例读取。
	InfoFileName = "instance.info"
)

// Identity 是持有者的自述：pid + 服务地址 + 启动时间。
type Identity struct {
	Pid       int64     `json:"pid"`
	BaseURL   string    `json:"baseUrl"`
	StartedAt time.Time `json:"startedAt"`
}

// BusyError 表示另一个实例已经持有该数据根的锁。
//
// Holder 为零值只可能是身份文件读不出来——锁是实打实抢不到的，身份只是附加信息。
type BusyError struct {
	Dir    string
	Holder Identity
}

func (e *BusyError) Error() string {
	switch {
	case e.Holder.Pid == 0:
		return fmt.Sprintf("数据目录 %s 已被另一个 mowen 实例占用", e.Dir)
	case e.Holder.BaseURL == "":
		return fmt.Sprintf("数据目录 %s 已被另一个 mowen 实例占用（pid=%d，启动于 %s）",
			e.Dir, e.Holder.Pid, e.Holder.StartedAt.Format(time.RFC3339))
	default:
		return fmt.Sprintf("数据目录 %s 已被另一个 mowen 实例占用（pid=%d，服务地址 %s）",
			e.Dir, e.Holder.Pid, e.Holder.BaseURL)
	}
}

// IsBusy 判定 err 是否为「已有实例在跑」。
func IsBusy(err error) bool {
	var busy *BusyError
	return errors.As(err, &busy)
}

// Lock 是已持有的实例锁，Release 之前内核保证互斥。
type Lock struct {
	file *os.File
	dir  string

	identity Identity
}

// Acquire 在 dir 下抢锁；dir 取 DBPath() 的父目录（= 数据根目录）。
//
// 抢不到返回 *BusyError（携带对方身份），其余错误是环境问题（目录不可写等）。
func Acquire(dir string) (*Lock, error) {
	if dir == "" {
		return nil, fmt.Errorf("数据目录为空，无法加锁")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录 %s 失败: %w", dir, err)
	}
	f, err := os.OpenFile(filepath.Join(dir, LockFileName), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("打开锁文件失败: %w", err)
	}
	if err := lockFile(f); err != nil {
		f.Close()
		if !errors.Is(err, errBusy) {
			return nil, err
		}
		holder, _ := readIdentity(dir)
		return nil, &BusyError{Dir: dir, Holder: holder}
	}
	l := &Lock{file: f, dir: dir, identity: Identity{Pid: int64(os.Getpid()), StartedAt: time.Now()}}
	if err := l.writeIdentity(); err != nil {
		unlockFile(f)
		f.Close()
		return nil, err
	}
	return l, nil
}

// SetBaseURL 补写服务地址：抢锁时端口还没绑定，Start 成功之后才有真 URL。
func (l *Lock) SetBaseURL(url string) {
	if l == nil || l.file == nil {
		return
	}
	l.identity.BaseURL = url
	_ = l.writeIdentity()
}

// Release 解锁并抹掉身份，免得下一个实例读到上一个进程的旧地址。
//
// 幂等：重复调用直接返回 nil。
func (l *Lock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	l.identity = Identity{}
	clearErr := os.WriteFile(filepath.Join(l.dir, InfoFileName), nil, 0o644)
	unlockFile(f)
	closeErr := f.Close()
	if clearErr != nil {
		return clearErr
	}
	return closeErr
}

func (l *Lock) writeIdentity() error {
	buf, err := json.Marshal(l.identity)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(l.dir, InfoFileName), buf, 0o644); err != nil {
		return fmt.Errorf("写实例身份失败: %w", err)
	}
	return nil
}

func readIdentity(dir string) (Identity, error) {
	raw, err := os.ReadFile(filepath.Join(dir, InfoFileName))
	if err != nil {
		return Identity{}, err
	}
	var id Identity
	if err := json.Unmarshal(raw, &id); err != nil {
		return Identity{}, err
	}
	return id, nil
}
