// Package subproc 收口「起子进程」这件事上唯一一处跨平台差别：Windows 上要不要给子进程配一张控制台。
//
// 为什么值得单独一个包：本产品有二十来处 exec.Command，散在 git 快照、ripgrep、node runner、
// 媒体处理、MCP stdio、后台 shell、OCR 这些互不相干的族里。它们要么全带这个标志、要么全不带 ——
// 少一处的症状不是报错，是用户屏幕上闪一下黑窗，没有任何断言接得住。
package subproc
