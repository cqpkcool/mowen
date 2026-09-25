package filesnap

import (
	"fmt"
	"strings"
)

// 逐文件的改动正文：芯片上那个「+246 −0」只说「改了多少」，这一层回答「改了哪几行」。
//
// 与 Diff 一样跑在**两张 tree 之间**（影子库的开工快照 vs 收尾快照），所以：
//   - 工作区后来又被下一轮改了，回头点开上一轮的收据仍然看到上一轮那份；
//   - 本轮删掉的文件也能看到（内容在 from 那张 tree 里，不必活到磁盘上）。

// patchMaxBytes 单个文件一次返回的字节上界。
//
// 为什么必须有上界：一次失控的批量重写能让单个文件的 diff 到几十 MB，而这条是用户点一下
// 就发的同步请求 —— 没有上界的表现是「点了那行，浏览器转圈到下一个轮次结束」。
// 截断按**整行**收口，绝不切在半行 diff 中间：前端要按 @@ 头算行号，半行会让后面所有行的
// 编号整体错位（错得比截断本身更难查）。
const patchMaxBytes = 512 << 10

// Patch 一个文件在 from→to 之间的 unified diff 原文。
//
// 刻意**不拿工作区那把锁**（与 Diff 不同）：tree-to-tree 的比较只读对象库，不碰索引也不碰
// 磁盘上的工作区，而拿锁会让它排在一次全树 `git add -A`（上界 addTimeoutSec=60s）后面 ——
// 用户点了行什么也没等到。Diff 需要那把锁是因为它自己会写索引。
//
// relPath 必须是**服务端自己算出的**工作区相对路径（斜杠分隔），不能是用户原样给的字符串：
// 调用方走 ToolContext.Resolve → Rel 这一段，既挡住沙箱外路径，也挡住以 `-` 开头会被
// 当成 git 选项的字符串。这里再兜一道形状校验，是因为传错了的表现是「git 报一句没人看得懂
// 的话」，而不是「拒绝」。
func (s *Snapshooter) Patch(worktree, from, to, relPath string) (string, bool, error) {
	if !s.Available() || from == "" || to == "" {
		return "", false, ErrUnavailable
	}
	rel := strings.TrimPrefix(strings.ReplaceAll(relPath, "\\", "/"), "./")
	if rel == "" || rel == "." || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "-") {
		return "", false, fmt.Errorf("filesnap: 非法的相对路径 %q", relPath)
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return "", false, fmt.Errorf("filesnap: 相对路径越出工作区 %q", relPath)
		}
	}
	out, err := s.run(worktree, s.gitDirOf(worktree), diffTimeoutSec,
		"diff", "--no-color", "--no-renames", "--unified=3", from, to, "--", rel)
	if err != nil {
		return "", false, fmt.Errorf("%w: git diff 单文件比对失败 %v%s", ErrUnavailable, err, briefOut(out))
	}
	return cutAtLineBoundary(out)
}

// cutAtLineBoundary 超上界时截到最后一个完整行，并回报是否截过。
func cutAtLineBoundary(out string) (string, bool, error) {
	if len(out) <= patchMaxBytes {
		return out, false, nil
	}
	head := out[:patchMaxBytes]
	if i := strings.LastIndex(head, "\n"); i >= 0 {
		head = head[:i+1]
	}
	return head, true, nil
}
