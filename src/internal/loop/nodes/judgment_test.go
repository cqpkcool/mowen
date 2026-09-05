package nodes

import (
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// TestApplyPassScore 验证节点通过阈值：passScore<=0 表示禁用（完全听模型判定），
// >0 表示分数低于阈值时强制判不通过。模型本就判不通过时不被改写。
func TestApplyPassScore(t *testing.T) {
	// passScore<=0：禁用阈值，完全沿用模型判定。
	j := &Judgment{Pass: true, Score: 50}
	applyPassScore(&loopdao.LoopNode{PassScore: 0}, j)
	if !j.Pass {
		t.Fatalf("passScore=0 不应改变判定，期望 Pass=true")
	}
	applyPassScore(&loopdao.LoopNode{PassScore: -1}, j)
	if !j.Pass {
		t.Fatalf("passScore<0 不应改变判定，期望 Pass=true")
	}

	// passScore>0 且分数达标：保持通过。
	j2 := &Judgment{Pass: true, Score: 90}
	applyPassScore(&loopdao.LoopNode{PassScore: 80}, j2)
	if !j2.Pass {
		t.Fatalf("score>=passScore 应保持 Pass=true")
	}

	// passScore>0 且分数不达标：强制不通过。
	j3 := &Judgment{Pass: true, Score: 60}
	applyPassScore(&loopdao.LoopNode{PassScore: 80}, j3)
	if j3.Pass {
		t.Fatalf("score<passScore 应强制 Pass=false，实际仍为 true")
	}

	// 模型本就判不通过：passScore 不改变结果。
	j4 := &Judgment{Pass: false, Score: 30}
	applyPassScore(&loopdao.LoopNode{PassScore: 80}, j4)
	if j4.Pass {
		t.Fatalf("模型判不通过时不应被改写为通过")
	}

	// nil 安全。
	applyPassScore(nil, j4)
	applyPassScore(&loopdao.LoopNode{PassScore: 80}, nil)
}
