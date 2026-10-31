package applypilot

import "testing"

func TestStrategy_SkipExpired(t *testing.T) {
	s := DefaultStrategy()
	j := JobPosting{ID: "j", Expired: true, ApplyURL: "https://a.co/1"}
	d := s.Decide(MatchScore{Final: 0.95}, j, sampleCandidate())
	if d.Action != ActSkip {
		t.Fatalf("失效 JD 应跳过，实得 %v", d.Action)
	}
}

func TestStrategy_SkipExcludeWord(t *testing.T) {
	s := DefaultStrategy()
	c := sampleCandidate()
	c.Preferences.ExcludeWords = []string{"签证"}
	j := JobPosting{ID: "j", Title: "Go 后端", Description: "需要办理签证担保", ApplyURL: "https://a.co/1"}
	d := s.Decide(MatchScore{Final: 0.95}, j, c)
	if d.Action != ActSkip {
		t.Fatalf("命中排除词应跳过，实得 %v", d.Action)
	}
}

func TestStrategy_SkipLowScore(t *testing.T) {
	s := DefaultStrategy()
	j := JobPosting{ID: "j", ApplyURL: "https://a.co/1"}
	d := s.Decide(MatchScore{Final: 0.3}, j, sampleCandidate())
	if d.Action != ActSkip {
		t.Fatalf("低于阈值应跳过，实得 %v", d.Action)
	}
}

func TestStrategy_ReviewWhenNotAuto(t *testing.T) {
	s := DefaultStrategy() // AutoSubmit=false
	j := JobPosting{ID: "j", ApplyURL: "https://a.co/1"}
	d := s.Decide(MatchScore{Final: 0.9}, j, sampleCandidate())
	if d.Action != ActReview {
		t.Fatalf("默认应进人工审核，实得 %v", d.Action)
	}
}

func TestStrategy_AutoWhenEnabled(t *testing.T) {
	s := Strategy{AutoSubmit: true, Threshold: 0.8}
	j := JobPosting{ID: "j", ApplyURL: "https://a.co/1"}
	d := s.Decide(MatchScore{Final: 0.9}, j, sampleCandidate())
	if d.Action != ActAuto {
		t.Fatalf("开启自动投递且达标应自动，实得 %v", d.Action)
	}
}

func TestStrategy_SkipNoApplyURL(t *testing.T) {
	s := DefaultStrategy()
	j := JobPosting{ID: "j"} // 无投递入口
	d := s.Decide(MatchScore{Final: 0.9}, j, sampleCandidate())
	if d.Action != ActSkip {
		t.Fatalf("无投递入口应跳过，实得 %v", d.Action)
	}
}
