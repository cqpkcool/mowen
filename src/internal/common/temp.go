package common

// temp.go：数据根下那一枚**公共工作目录** `<数据根>/work`，以及它下面那几棵树的落点规则。
//
// 2026-10-27 用户裁定分两步：先把散进系统 `%TEMP%` 的一次性暂存收回数据根（`work/temp`），
// 再把 temp / template / uploads 三棵并进同一枚父目录 —— 这样文件工具的沙箱只需多**一个圈**
// （`work` 本身），而不是三个各判一次前缀。
// 同一天补的第四棵是 `work/tempagentloop`（模板整理那条循环的会话档案）：它同样只多认那一圈，
// 但**不在绑定那一刻建**，理由写在 AgentLoopTempRoot 头上。
//
// 中枢只管一类东西：**用完即走的暂存**（转 HTML 的临时 docx、页面图、抽帧、内核落盘目录等）。
// 刻意不管另一类——「原子落盘的伴生 .tmp」：它们必须与目标文件**同目录**，跨目录/跨卷的
// rename 会失败（见 filesnap/restore.go 与 docproc/ooxml 各自头上的理由），把它们挪进中枢
// 不是整洁，是把「宁可留下 .tmp 也不能毁原件」的保证改成「改名失败当场截断重写」。
//
// 还有一条不能被重定向污染的判据：ThrowawayBuildDir / htmlprint 的发现链问的是
// 「系统临时目录在哪」（%TEMP%\go-build 里的 exe 是跑完就没的构建产物，决定数据根落点）。
// 那些地方必须继续直调 os.TempDir()，不许换成 TempRoot()。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// WorkDirName 数据根下公共工作目录的名字。
//
// 刻意与 `<数据根>/workspace`（员工工作目录，沙箱第 1 圈）不同名：两者在沙箱里是两条独立
// 的包含性判断，名字叫混了，读代码的人会以为 workspace 就是 work 的子目录。
const WorkDirName = "work"

var (
	hubMu   sync.RWMutex
	hubBind string // 已绑定的公共工作目录；空＝未绑定
)

// WorkRoot 已绑定的公共工作目录（`<数据根>/work`）；未绑定返回空串。
func WorkRoot() string {
	hubMu.RLock()
	defer hubMu.RUnlock()
	return hubBind
}

// TempRoot 当前暂存根：绑定过就是 `<数据根>/work/temp`，没绑定回落系统临时目录。
//
// 回落而不是报错：装配不全的单测、独立跑的工具链都没有数据根，硬报错会让它们没法跑；
// 而缺省那一条与旧行为逐字相同（旧形状就是各处直接 os.MkdirTemp("")）。
func TempRoot() string {
	if w := WorkRoot(); w != "" {
		return filepath.Join(w, TempDirName)
	}
	return os.TempDir()
}

// WorkDirOf 数据根下公共工作目录（`<数据根>/work`）。纯函数：绑定与否都按此拼，
// 装配、使用方与测试夹具共用同一条形状（拼两次就会漂出第二套货币）。
func WorkDirOf(dataRoot string) string {
	return filepath.Join(strings.TrimSpace(dataRoot), WorkDirName)
}

// UploadsDirOf 数据根下上传附件目录（`<数据根>/work/uploads`）。纯函数，装配与测试都用它。
func UploadsDirOf(dataRoot string) string {
	return filepath.Join(WorkDirOf(dataRoot), UploadsDirName)
}

// BindWorkRoot 把公共工作目录绑到 `<dataRoot>/work`，并确保它与它下面的 temp/uploads 存在。
// 返回绑定后的绝对路径；dataRoot 空白、命中危险目录判据、或不落盘成功时返回错误、绑定不动。
//
// 【安全】work 会被登记进文件工具的第二条沙箱圈，所以绑定这一刻要过一次
// IsForbiddenWorkingDir（与员工工作目录同一条判据）。判据吃的是**数据根自己**而不是拼好的
// `<根>/work`：`C:\Windows` 拼上 work 变成 `C:\Windows\work`，那条判据按后缀匹配认不出它，
// 于是「整棵 Windows 目录被划进沙箱」会一路放行；判数据根本尊才拦得住。
//
// 只判这一处，不再对拼好的 `<根>/work` 补判第二次：那条永远够不着——判据的三类靶子
// （盘符根、精确命中的系统目录名、家目录与凭据目录前缀）里，没有任何一枚以 work 结尾，
// 也没有任何一枚能在父级不命中时靠多一层 /work 命中。多余的那一道会被变异测试判成杀不掉。
func BindWorkRoot(dataRoot string) (string, error) {
	if IsBlank(dataRoot) {
		return "", os.ErrInvalid
	}
	root := AbsNorm(dataRoot)
	if forbidden, why := IsForbiddenWorkingDir(root); forbidden {
		return "", fmt.Errorf("危险数据根，不能建立公共工作目录: %s（%s）", root, why)
	}
	p := AbsNorm(WorkDirOf(root))
	for _, sub := range []string{p, filepath.Join(p, TempDirName), filepath.Join(p, UploadsDirName)} {
		if err := EnsureDir(sub); err != nil {
			return "", err
		}
	}
	hubMu.Lock()
	hubBind = p
	hubMu.Unlock()
	return p, nil
}

// MkdirTemp 在中枢根下建一枚一次性暂存目录（形状与 os.MkdirTemp 一致，只换落点）。
// 调用方负责用完 RemoveAll —— 中枢不替人收尸，但 SweepTempRoot 会把上一轮崩溃
// 没来得及删的残骸在启动时清掉。
//
// 建之前先 EnsureDir 一次：中枢根可能被别人整棵删掉（单测夹具的 t.TempDir 回收、
// 手工清理数据目录），而「暂存根不在」不是这一趟的错，不该让一次转格式白白报死。
func MkdirTemp(pattern string) (string, error) {
	root := TempRoot()
	if err := EnsureDir(root); err != nil {
		return "", err
	}
	return os.MkdirTemp(root, pattern)
}

// AgentLoopTempRoot 模板整理那条 agent 循环的**会话根**（`<数据根>/work/tempagentloop`）；
// 未绑定回落 `<系统临时目录>/tempagentloop`，与 TempRoot 同一手：装配不全的单测要能跑。
//
// 刻意**不**由 BindWorkRoot 预建这一棵：它只在真上传一份文档时才长东西，绑定那一刻建一枚
// 永远空着的目录，等于往数据根里添一枚没有任何日志会解释的条目。用时自建（见 MkdirAgentLoopTemp）。
func AgentLoopTempRoot() string {
	if w := WorkRoot(); w != "" {
		return filepath.Join(w, TempAgentLoopDirName)
	}
	return filepath.Join(os.TempDir(), TempAgentLoopDirName)
}

// MkdirAgentLoopTemp 在会话根下按名字建一枚会话目录，返回绝对路径；名字由调用方给定。
//
// 建之前先 EnsureDir 一次，理由与 MkdirTemp 逐字相同：暂存根可能被夹具或手工清理整棵收走，
// 「根不在」不是这一趟的错，不该让一次上传白报死（实测症状是一片「转格式失败」）。
//
// 【边界】name 必须是单层段。这个名字来自用户在上传弹窗里填的那一格（multipart），而这一层
// 是它变成盘上形状的唯一边界——放过 `..` 或带分隔符的一段，就是开了一个「往 work 圈外建目录」的口。
// 与 SanitizeSegment 的分工要说清：那一枚修的是**平台不能创建**的字符（控制符、Windows 禁符），
// 它不裁分隔符，所以这里的拒绝不能被它替代。
func MkdirAgentLoopTemp(name string) (string, error) {
	if IsBlank(name) {
		return "", os.ErrInvalid
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." || IsReservedName(name) {
		return "", fmt.Errorf("这个名字做不了会话目录：%q（含路径分隔、点号目录或平台保留名）", name)
	}
	root := AgentLoopTempRoot()
	if err := EnsureDir(root); err != nil {
		return "", err
	}
	p := filepath.Join(root, name)
	if err := os.Mkdir(p, 0o755); err != nil {
		return "", err
	}
	return p, nil
}

// maxTempSweepAge 启动清扫的年龄线：比它旧的暂存残骸一律删。
//
// 取 1 小时而不是「全删」：并发跑的第二枚进程（冒烟、e2e、桌面第二实例）可能正握着
// 一枚刚建几十秒的目录，全删会把它的活干到一半的临时文件抽走；而真正要收的尸
// 都是上一轮崩溃留下的，年龄必然远超一小时。
const maxTempSweepAge = time.Hour

// SweepTempRoot 清扫暂存根下超过年龄线的残留条目，返回删掉的条数。
// 只扫一层、只删文件或目录整棵；根不存在（还没绑定过）时静默返回 0。
func SweepTempRoot() (int, error) {
	return sweepUnder(TempRoot(), time.Now().Add(-maxTempSweepAge))
}

// SweepAgentLoopTemp 清扫会话根下超龄的会话目录，返回删掉的条数。
//
// 与 SweepTempRoot 分两枚而不合成一枚：两棵根的账要分开念（启动日志那句「收掉 N 条」得说清
// 是哪一棵），而判据本体（年龄线）两边共用同一个 maxTempSweepAge 与 sweepUnder。
//
// 这一枚是「失败保留」那半条生命周期的收尸人：上传那趟失败时档案整棵留在盘上给人看，
// 没有它就变成永久堆积——用户选择不删失败现场，代价就得由这里付。
func SweepAgentLoopTemp() (int, error) {
	return sweepUnder(AgentLoopTempRoot(), time.Now().Add(-maxTempSweepAge))
}

// sweepUnder 删 root 一层里 ModTime 早于 cutoff 的条目。
// 从 SweepTempRoot 分出来纯为可测：年龄线在测里用 Chtimes 造，不拿墙上时钟赌。
func sweepUnder(root string, cutoff time.Time) (int, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue // 读不到年龄就跳过：宁可留一条残骸，不拿「猜」去删别人正用的东西
		}
		if info.ModTime().After(cutoff) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err == nil {
			removed++
		}
	}
	return removed, nil
}
