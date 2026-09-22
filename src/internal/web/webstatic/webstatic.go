// Package webstatic 读取嵌入的前端资源，并支持「分片目录」：
// 一个资源既可以整体放在 static/<name>，也可以拆成 static/split/<name>/NNN-xxx.js 若干分片，
// 读取时按分片文件名升序拼接成该资源的内容。
//
// 为什么要分片而不是一个大文件：app.js 曾有 13,436 行、一个闭包包住全部状态，
// 任何一次改动都要在几万行里定位；但契约测试（按文件名 + 精确缩进锚定源码片段）
// 和浏览器加载（单文件 classic script，靠同一 IIFE 的函数提升互相引用）都不允许把它拆成多个真脚本。
// 拼接层让源码可以按职责分片，同时产物逐字节等于拆分前的那个文件。
package webstatic

import (
	"bytes"
	"io/fs"
	"strings"
)

// SplitRoot 分片目录的父目录名（相对资源所在目录）：static/split/app.js/01-util.js。
const SplitRoot = "split"

// Read 读取 fsys 里 rel 指向的资源；存在同名分片目录时返回分片拼接结果。
// rel 形如 "static/app.js"（与 embed.FS 的键一致）。
func Read(fsys fs.FS, rel string) ([]byte, error) {
	dir := SplitDirOf(rel)
	ents, err := fs.ReadDir(fsys, dir)
	if err != nil || len(ents) == 0 {
		// 目录不存在或为空 → 整体文件就是真源
		return fs.ReadFile(fsys, rel)
	}
	var buf bytes.Buffer
	for _, e := range ents { // fs.ReadDir 已按文件名升序返回
		if e.IsDir() {
			continue
		}
		b, err := fs.ReadFile(fsys, dir+"/"+e.Name())
		if err != nil {
			return nil, err
		}
		buf.Write(b)
	}
	if buf.Len() == 0 {
		return fs.ReadFile(fsys, rel)
	}
	return buf.Bytes(), nil
}

// SplitDirOf 由资源路径推出它的分片目录：static/app.js → static/split/app.js。
func SplitDirOf(rel string) string {
	i := strings.LastIndexByte(rel, '/')
	if i < 0 {
		return SplitRoot + "/" + rel
	}
	return rel[:i] + "/" + SplitRoot + "/" + rel[i+1:]
}
