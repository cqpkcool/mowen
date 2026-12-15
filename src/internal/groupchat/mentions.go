package groupchat

// @提及解析：1:1 移植 DS-Bot 的 src/shared/mentions.js（客户端与服务端共用同一规则）。
// 一处规则、一处消费者：群主选人、前端画气泡都按这几个函数，用户 @ 了谁就真叫谁。
//
// 规则的要害（照抄原注释）：
//   - @ 后面字母/数字/_/-// 接着算更长的词；"/" "\" 或 ".词" 算路径，不叫人；
//   - @ 前面是字母/数字/_/./ 算出的是地址（a@b、medium.com/@Writer），不叫人；
//   - 代码块 / 行内代码 / Markdown 链接是字面量，里面的 @ 不算；
//   - 长名字优先，所以 @新 Bot 2 不会被切成 @新 Bot。

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// AllWords @所有人 的同义词（DS-Bot ALL_WORDS）。
var AllWords = []string{"all", "everyone", "所有人", "全体"}

// UserNames 不能当成员名的词（DS-Bot USER_NAMES）。
var UserNames = []string{"user", "you"}

var (
	// NAME_GOES_ON: 名字后面接这些字符说明是更长的词或路径。
	nameGoesOn = regexp.MustCompile(`^(?:[a-z0-9_\-/\\]|\.[a-z0-9_-])`)
	// ADDRESS_BEFORE: @ 前面接这些字符说明是邮箱/网址。
	addressBefore = regexp.MustCompile(`[a-z0-9_./]`)
	// LITERAL: 代码块 / 行内代码 / Markdown 链接。
	literalRe = regexp.MustCompile("(?s)```[\\s\\S]*?(?:```|$)|`[^`\n]*`|\\[[^\\]\n]*\\]\\([^)\\s]*(?:\\s+(?:\"[^\"\n]*\"|'[^'\n]*'))?\\)")
)

// NameProblem 校验成员名能不能被 @ 唯一指认；返回空串表示合法。
func NameProblem(name string) string {
	text := strings.TrimSpace(name)
	if text == "" {
		return "成员需要一个名字"
	}
	if strings.ContainsAny(text, "@`\r\n") {
		return "成员名不能包含 @、` 或换行"
	}
	lower := strings.ToLower(text)
	for _, w := range AllWords {
		if lower == w {
			return "「" + text + "」在群里等于 @所有人，不能当成员名"
		}
	}
	for _, w := range UserNames {
		if lower == w {
			return "「" + text + "」在群里代表用户，不能当成员名"
		}
	}
	return ""
}

// memberAt 群成员在 @解析里的最小视图。
type memberAt struct {
	ID   string
	Name string
}

// Mention 一处 @命中：要么点名一个成员（WorkerID 非空），要么点名所有人（All=true）。
type Mention struct {
	Start    int
	End      int
	WorkerID string
	All      bool
}

// fitsAt 判断 text[at:] 是否以 word 开头（忽略大小写），且后面不接「更长的词」。
func fitsAt(text string, at int, word string) bool {
	if at < 0 || at+len(word) > len(text) {
		return false
	}
	if !strings.EqualFold(text[at:at+len(word)], word) {
		return false
	}
	rest := text[at+len(word):]
	if rest == "" {
		return true
	}
	return !nameGoesOn.MatchString(rest)
}

// literalSpans 代码块 / 链接 / 引用这些「字面量」的区间，@ 落在里面不算数。
func literalSpans(text string) [][2]int {
	spans := [][2]int{}
	for _, m := range literalRe.FindAllStringIndex(text, -1) {
		spans = append(spans, [2]int{m[0], m[1]})
	}
	return spans
}

func overlaps(spans [][2]int, start, end int) bool {
	for _, s := range spans {
		if start < s[1] && s[0] < end {
			return true
		}
	}
	return false
}

// Mentions 解析 text 里所有 @成员 / @all，按出现顺序返回。
// members 传群成员的 (workerID, name) 列表；长名字优先匹配，名字可含空格。
func Mentions(text string, members []memberAt) []Mention {
	skip := literalSpans(text)
	byLen := append([]memberAt(nil), members...)
	sort.SliceStable(byLen, func(i, j int) bool {
		return len(byLen[i].Name) > len(byLen[j].Name)
	})
	out := []Mention{}
	for at := 0; at < len(text); {
		idx := strings.IndexByte(text[at:], '@')
		if idx < 0 {
			break
		}
		at += idx
		if at > 0 {
			r, _ := utf8.DecodeLastRuneInString(text[:at])
			if addressBefore.MatchString(string(r)) {
				at++
				continue
			}
		}
		if overlaps(skip, at, at+1) {
			at++
			continue
		}
		hit := -1
		for i, m := range byLen {
			if m.Name != "" && fitsAt(text, at+1, m.Name) {
				hit = i
				break
			}
		}
		if hit >= 0 {
			m := byLen[hit]
			out = append(out, Mention{Start: at, End: at + 1 + len(m.Name), WorkerID: m.ID})
			at += 1 + len(m.Name)
			continue
		}
		allWord := ""
		for _, w := range AllWords {
			if fitsAt(text, at+1, w) {
				allWord = w
				break
			}
		}
		if allWord != "" {
			out = append(out, Mention{Start: at, End: at + 1 + len(allWord), All: true})
			at += 1 + len(allWord)
			continue
		}
		at++
	}
	return out
}

// MentionsIn 只取 workerID 列表与是否 @all（openingCall 的输入）。
func MentionsIn(text string, members []memberAt) (ids []string, all bool) {
	for _, m := range Mentions(text, members) {
		if m.All {
			all = true
		} else if m.WorkerID != "" {
			ids = append(ids, m.WorkerID)
		}
	}
	return ids, all
}
