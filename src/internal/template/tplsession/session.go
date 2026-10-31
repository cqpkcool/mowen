package tplsession

// session.go：档案的**生命周期**——建目录、逐段追加、原子落盘、成功即删／失败留着。
//
// 每次追加都 flush 一次，不是「反正文件小」：那条循环最容易死在模型调用之间（超时、进程被打断），
// 而恰恰是那种时刻最需要现场。只在 Close 写文件的话，崩溃那一趟盘上什么都没有，
// 「失败保留」这半条承诺就只兑现了「handler 自己 catch 住的失败」。

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
)

// SessionNamePrefix 会话 id 的前缀（进 common.IDOf）。
const SessionNamePrefix = "als"

// maxNameRunes 目录名里那一段用户可填的名字的上限（按字算）。
//
// 取 60 字：Windows 单段路径上限 255，而这一枚还要拼上「-<id>」（id 本身 20 字符）与整棵
// 数据根前缀。名字填得再长，超出部分对「这是哪一趟」也没有辨识价值，辨识由 id 负责。
const maxNameRunes = 60

// Session 一趟会话的档案写入器。
//
// **可 nil 调用**：留痕建不起来不该让一次上传白报死（那时文档照样整理完，回执里念一声就行）。
// 每个方法开头判一次而不是让调用方到处 if s != nil，是为了少一处「忘了判空而 panic」的活路。
type Session struct {
	// mu 罩住 rec 与落盘：那一趟是单 goroutine 的，但 flush 会读整个 rec，
	// 而 handler 那一侧的 defer 与业务代码在不同路径上碰同一个会话。
	mu sync.Mutex
	// rec 档案本体（json 形状见 record.go）。
	rec Record
	// dir 会话目录绝对路径。
	dir string
	// done 已被 MarkDone（⇒ Close 走删除那一支）。
	done bool
}

// Open 建一枚会话目录并发下档案骨架，返回可直接 nil 调用的写入器。
//
// 目录名是 `<净化后的会话名>-<id>`：名字给人认（「哪一趟是我的」），id 保唯一与次序
// （同一份文档连传两次会撞名，撞了也不是同一趟）。净化只保证**不会**因此报死：
// 分隔符换成下划线、超长裁字，剩下的交给 common.MkdirAgentLoopTemp 那道边界判。
func Open(displayName, model, spec string) (*Session, error) {
	id := common.IDOf(SessionNamePrefix)
	base := sanitizeName(displayName)
	dir, err := common.MkdirAgentLoopTemp(base + "-" + id)
	if err != nil {
		return nil, err
	}
	s := &Session{dir: dir, rec: Record{
		ID:        id,
		Name:      base,
		Scratch:   dir,
		StartedAt: stamp(),
		Status:    StatusRunning,
		Model:     model,
	}}
	if spec != "" {
		// 说明书整份存：它是当时真正的输入之一，而用户改完那一格就看不见上一版写了什么。
		s.rec.Spec = spec
	}
	if err := s.flush(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("会话目录建好了但档案写不下去 %s：%w", dir, err)
	}
	return s, nil
}

// sanitizeName 把用户填的那一格修成能当目录名用的单段：分隔符换下划线、裁长、去空。
// 兜底给 "session"——空名不该整趟报死，辨识本来由 id 负责。
//
// 空白要在净化**之前**判掉：common.SanitizeSegment 在 Windows 上会把空串补成 "_"，
// 拿它的输出再判空会让同一份档案在非 Windows 上叫 "session"、在这台机器上叫 "_"。
func sanitizeName(raw string) string {
	if common.IsBlank(raw) {
		return "session"
	}
	s, _ := common.SanitizeSegment(raw)
	s = strings.NewReplacer("/", "_", `\`, "_").Replace(s)
	s = strings.Trim(s, ".")
	if r := []rune(s); len(r) > maxNameRunes {
		s = string(r[:maxNameRunes])
	}
	if s == "" {
		s = "session"
	}
	return s
}

// Dir 会话目录绝对路径。
func (s *Session) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// ID 会话 id。
func (s *Session) ID() string {
	if s == nil {
		return ""
	}
	return s.rec.ID
}

// ScratchHint 失败回执里要念的那一句；没有档案时回空串（不许硬凑一句）。
//
// 为什么必须由包自己出这一句：「失败保留」这条裁定兑现与否，全看用户能不能找到那一棵目录。
// 只说「没有保存任何文件」而不给路径，那份留痕就等于不存在。
func (s *Session) ScratchHint() string {
	if s == nil || s.dir == "" {
		return ""
	}
	return "（过程留痕在 " + s.dir + "，下次启动满一小时后自动清）"
}

// SetTools 记下这一趟被允许真去调用的工具名。
func (s *Session) SetTools(names []string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.rec.Tools = append([]string(nil), names...)
	err := s.flushLocked()
	s.mu.Unlock()
	_ = err // 档案写不下去不该打断这一趟：盘上有没有它，都不改变模板的产出
}

// SetLimits 记下两个轮数上限（**当时生效的那一对数**，不是配置缺省的转抄）。
func (s *Session) SetLimits(maxRepair, maxToolRounds int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.rec.Limits = Limits{MaxRepair: maxRepair, MaxToolRounds: maxToolRounds}
	err := s.flushLocked()
	s.mu.Unlock()
	_ = err
}

// AppendRound 追加一轮往来：Text 超上限就裁，并如实标 Truncated。
func (s *Session) AppendRound(r Round) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if rr := []rune(r.Text); len(rr) > MaxFieldChars {
		r.Text = string(rr[:MaxFieldChars])
		r.Truncated = true
	}
	if r.Usage.Total == 0 {
		r.Usage.Total = r.Usage.Prompt + r.Usage.Completion
	}
	s.rec.Rounds = append(s.rec.Rounds, r)
	err := s.flushLocked()
	s.mu.Unlock()
	_ = err
}

// WriteArtifact 往会话目录里写一枚文件（底稿、候选清单、页面图），并在档案里记下指针。
//
// rel 由调用方的代码给出（不是用户输入），所以这里不设边界判据；要建子目录（pages/）
// 由 MkdirAll 顺手做。内容与指纹同批算：档案里那句「存了 43 万字节」必须量得出来。
func (s *Session) WriteArtifact(kind, rel string, data []byte) (string, error) {
	if s == nil {
		return "", nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := filepath.Join(s.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	if err := common.WriteFile(p, data, 0o644); err != nil {
		return "", err
	}
	sum := sha1.Sum(data)
	s.rec.Files = append(s.rec.Files, File{
		Kind:  kind,
		Path:  filepath.ToSlash(rel),
		Bytes: int64(len(data)),
		SHA1:  hex.EncodeToString(sum[:]),
	})
	if err := s.flushLocked(); err != nil {
		return p, err
	}
	return p, nil
}

// NoteFailure 记下这一趟为什么死——handler 报给用户的那一句原文，两边不许各写一套。
func (s *Session) NoteFailure(why string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.rec.Error = why
	err := s.flushLocked()
	s.mu.Unlock()
	_ = err
}

// MarkDone 宣告这一趟成了：Close 会整棵删掉目录（成功即删）。
func (s *Session) MarkDone() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.done = true
	s.rec.Status = StatusOK
	s.mu.Unlock()
}

// Close 收尾。两条出路：
//   - 已 MarkDone ⇒ RemoveAll 整棵目录（模板已经落到 work/template，档案没有留的价值）；
//   - 否则 ⇒ 补上终态与 EndedAt、最后一次落盘，目录留在盘上给人看，由 common.SweepAgentLoopTemp 收尸。
//
// 没记过原因的失败补一句「没走到落盘」：档案里 Error 为空而 Status=failed，
// 读的人无法区分「 handler 忘了记」与「这一趟本来就没原因」。
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		if err := os.RemoveAll(s.dir); err != nil {
			return fmt.Errorf("删掉会话目录 %s 失败：%w", s.dir, err)
		}
		return nil
	}
	if s.rec.Error == "" {
		s.rec.Error = "这一趟没走到落盘（handler 没有记下具体原因）"
	}
	s.rec.Status = StatusFailed
	s.rec.EndedAt = stamp()
	return s.flushLocked()
}

// flush 原子落盘：先写 session.json.tmp 再改名（与目标同目录，跨目录 rename 在 Windows 会失败）。
func (s *Session) flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flushLocked()
}

// flushLocked 落盘本体。调用方必须已持锁（Open 里那一处例外，它还没有别的访问者）。
func (s *Session) flushLocked() error {
	return writeAtomic(s.dir, s.rec)
}

// writeAtomic 把一份档案写成 <dir>/session.json。单独分出来只为可测：
// 判据可以直接对着一份 Record 验落盘形状，不必先走一遍 Open。
func writeAtomic(dir string, rec Record) error {
	body, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err // Record 里全是可以序列化的形状；真到了这一步就是本包自己的错
	}
	tmp := filepath.Join(dir, "session.json.tmp")
	if err := common.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "session.json"))
}

// stamp 档案里的时间戳。带时区：失败现场是拿来看「几点几分」的，UTC 与本地差几小时最误导人。
func stamp() string {
	return time.Now().Format(time.RFC3339)
}
