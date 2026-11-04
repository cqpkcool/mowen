package web

// 第 17 轮 · P-5：界面走出来的档案必须把「简历正文」一起带回后端。
//
// 这一支为什么只能钉盘上原文：截图跑通整条链时抓到一条真缺陷——按界面走
// （上传原件 → AI 生成档案 → 保存档案）之后，每一轮都是「定制 0」，队列里写着
// 「简历原件读不出来（…md）：docproc: 不支持的文档格式」。根因不在后端：
//   - extract 那条路由只回草稿、不写盘，草稿里的 resume_text 落盘的唯一机会是随后那次 PUT；
//   - PUT 的「留空沿用盘上那一份」(workflow_candidate_handler.go 的 saveCandidate) 在无档案可沿时
//     等于留空；
//   - 定制步骤 resumeBaseText 在无正文时只能用 docproc 重读原件，而注册表压根没有 .md/.txt 的读者
//     （那条硬事实记在 docproc/registry.go 的 knownExt；extract 那一支是按纯文本特判读字节的）。
//
// 于是「同一份文件，两条路读法不一致」：上传时读得出正文、定制时读不出。症状看着像格式不支持，
// 换格式才是解法——其实解法是保存时把那一份已经读出来的正文带回去。
//
// 判据钉的是「保存那一支发得出 resume_text」这一眼，不钉文案。

import (
	"strings"
	"testing"
)

const wfCandidateShard = "static/split/app.js/16h-workflow-candidate.js"

// TestStatic_CandidateSaveBodyCarriesResumeText PUT 的 body 必须带上那一份读出来的正文。
func TestStatic_CandidateSaveBodyCarriesResumeText(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, wfCandidateShard))

	body := wfShardWindow(t, js, "function wfCandBody", "wfCandBody")
	if got := strings.Count(body, "resume_text: wfCandMeta.resumeText,"); got != 1 {
		t.Errorf("保存 body 没带 resume_text（出现 %d 次，应为 1）：界面上存的档案会没有正文，"+
			"定制步骤只能拿 docproc 重读原件，而 .md/.txt 没有读者——每一轮「定制 0」", got)
	}
	// 顺序判据：正文与原件路径同批带回去。少了任一枚，另一枚都救不了那一轮（路径管发附件，正文管定制依据）。
	if !strings.Contains(body, "resume_path: wfCandMeta.resumePath,") {
		t.Errorf("保存 body 少了 resume_path：定制与真投递发不出那份原件")
	}

	// 取值来源：meta 上那一格必须被「填表」那一步接住（GET 与 extract 草稿都走 wfFillCandForm）。
	fill := wfShardWindow(t, js, "function wfFillCandForm", "wfFillCandForm")
	if got := strings.Count(fill, "wfCandMeta.resumeText = v.resume_text || '';"); got != 1 {
		t.Errorf("填表那一步没接住回包里的 resume_text（出现 %d 次，应为 1）：body 那枚会永远发空串", got)
	}

	// 声明处也要有这一格：漏了它，上面两处读的都是 undefined，界面照旧「保存成功」。
	if got := strings.Count(js, "resumePath: '', resumeText: '' }"); got != 1 {
		t.Errorf("wfCandMeta 的声明里没有 resumeText 这一格（出现 %d 次，应为 1）", got)
	}
}

// TestStatic_CandidateDraftKeepsInvisibleMeta 草稿那一支不许把来历抹掉：
// extract 回的是新对象（模型给过 id），前端必须用盘上那一份的 id/created_at/status/resume_path 覆盖回去。
// resume_text 是这一轮新读出来的正文，反过来必须留草稿那份——两处方向相反，正是这一格最容易改错的地方。
func TestStatic_CandidateDraftKeepsInvisibleMeta(t *testing.T) {
	js := jsStripLineComments(readSplitShard(t, wfCandidateShard))
	up := wfShardWindow(t, js, "function wfCandUpload", "wfCandUpload")
	for _, needle := range []string{
		"c.id = wfCandMeta.id;",
		"c.created_at = wfCandMeta.createdAt;",
		"c.status = wfCandMeta.status;",
		"c.resume_path = (d && d.resumePath) || '';",
	} {
		if !strings.Contains(up, needle) {
			t.Errorf("草稿那一支少了 %s：新档案会顶掉旧档案或丢掉原件路径", needle)
		}
	}
	// 草稿的 resume_text 不许被抹：它由 candidateJSON 整体序列化带出，前端只覆盖上面那四格。
	if strings.Contains(up, "c.resume_text =") {
		t.Errorf("草稿那一支自己覆盖了 resume_text：正文来源被改写，而它是定制唯一的依据")
	}
	// 覆盖完四格就交给填表那一步（它负责把正文接进 meta）——少这一次转接，body 那枚读到的还是旧值。
	if got := strings.Count(up, "wfFillCandForm(c,"); got != 1 {
		t.Errorf("草稿没走 wfFillCandForm 转手（出现 %d 次，应为 1）", got)
	}
}
