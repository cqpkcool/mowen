package common

import (
	"path/filepath"
	"strings"

	"github.com/mozillazg/go-pinyin"
)

// workerDefaultDirPrefix 留空工作目录的默认前缀：./.mowen/workspace/。
//
// ⚠ 这个形状是**应用自己派生的标记**，不是「按进程 cwd 打开的那条相对路径」：
// 它在创建 worker 时被写进库（workers.working_dir），之后每次读都必须按**当时的数据根**重解，
// 见 ResolveWorkingDir 里那条 remap。留着这个字面量而不是改成绝对路径，是为了让存量那批行
// 不迁移也能被认出来；把它换掉（含大小写、含分隔符写法）会让那批行再也认不出来。
const workerDefaultDirPrefix = "./.mowen/workspace/"

// WorkerDefaultTail 把「默认形状」拆出后半段（<拼音>，或它下面的更深层）。
// 分隔符先统一成 /，所以 `.\.mowen\workspace\X` 这种写法同样认。
// 第二个返回值 false 表示这份取值不是默认形状（含空串、前缀不符、只有前缀没有目录名）。
func WorkerDefaultTail(raw string) (string, bool) {
	q := strings.TrimSpace(raw)
	if q == "" {
		return "", false
	}
	q = filepath.ToSlash(q)
	if !strings.HasPrefix(q, workerDefaultDirPrefix) {
		return "", false
	}
	tail := strings.Trim(q[len(workerDefaultDirPrefix):], "/")
	if tail == "" || tail == "." {
		return "", false
	}
	return tail, true
}

// WorkerDefaultWorkingDir 根据 worker 名推导默认工作目录：./.mowen/workspace/<拼音大写字母>。
//
// 中文名转拼音（去声调）并大写；非中文字符仅保留字母/数字并大写，空白与标点等被移除。
// 当拼音/清理后为空（如纯符号名）时回落到原名清理值，仍为空则回落到 "WORKER"。
//
// 注意 go-pinyin 的 LazyPinyin 会丢弃所有非汉字（含 ASCII 字母/数字），
// 因此这里逐 rune 处理：汉字走 pinyin，字母数字原样保留，其余丢弃。
func WorkerDefaultWorkingDir(name string) string {
	dir := pinyinUpperLetters(name)
	if dir == "" {
		dir = keepAlnum(name)
	}
	if dir == "" {
		dir = "WORKER"
	}
	return workerDefaultDirPrefix + dir
}

// ResolveWorkerWorkingDir worker 工作目录解析（留空即按 worker 名分配默认目录）：
//   - raw 非空白 → ResolveWorkingDir 正常解析（相对/绝对均按原逻辑；默认形状按数据根重解）
//   - raw 空白   → 按 worker 名推导 ./.mowen/workspace/<拼音大写>（不再共享全局 workspace）
//
// name 为空（如调用方拿不到 worker）时 ResolveWorkingDir 内部回落 fallbackWorkspace。
// fallbackWorkspace 就是数据根下的工作区（<rootDir>/workspace），默认目录也落它下面 ——
// 与兜底同一套货币，不另开第三套。
func ResolveWorkerWorkingDir(raw string, name string, fallbackWorkspace string) string {
	if IsBlank(raw) {
		if !IsBlank(name) {
			raw = WorkerDefaultWorkingDir(name)
		}
	}
	return ResolveWorkingDir(raw, fallbackWorkspace)
}

// pinyinUpperLetters 把字符串转成「拼音大写字母」：汉字转拼音大写，其余仅保留字母/数字并大写。
func pinyinUpperLetters(s string) string {
	args := pinyin.NewArgs()
	var b strings.Builder
	for _, r := range s {
		if isHan(r) {
			if py := pinyin.LazyPinyin(string(r), args); len(py) > 0 {
				b.WriteString(py[0])
			}
		} else if isAlnum(r) {
			b.WriteRune(r)
		}
	}
	return strings.ToUpper(b.String())
}

// keepAlnum 仅保留字母与数字（用于回落命名）。
func keepAlnum(s string) string {
	var b strings.Builder
	for _, r := range s {
		if isAlnum(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// isHan 判断是否为常用汉字（CJK 统一表意文字基本区）。
func isHan(r rune) bool {
	return r >= 0x4e00 && r <= 0x9fff
}
