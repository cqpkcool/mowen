package common

import (
	"strings"

	"github.com/mozillazg/go-pinyin"
)

// workerDefaultDirPrefix 留空工作目录的默认前缀：./.mowen/workspace/。
const workerDefaultDirPrefix = "./.mowen/workspace/"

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
//   - raw 非空白 → ResolveWorkingDir 正常解析（相对/绝对均按原逻辑）
//   - raw 空白   → 按 worker 名推导 ./.mowen/workspace/<拼音大写>（不再共享全局 workspace）
//
// name 为空（如调用方拿不到 worker）时 ResolveWorkingDir 内部回落 fallbackWorkspace。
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
