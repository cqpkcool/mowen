package e2erun

import (
	"os/exec"
	"testing"
	"time"
)

// TestRunBoundedKillsHungRunner 卡死的子进程必须在 Go 侧被强制收口。
//
// 这是长任务的硬要求：agent loop 引擎只在节点之间检查取消与上限，若 e2e 子进程永不退出，
// 整轮任务就被永久钉死在该节点——所以 --timeout 不能只是「请求 runner 自己收手」。
func TestRunBoundedKillsHungRunner(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("本机无 node，跳过子进程超时兜底测试")
	}
	start := time.Now()
	// 挂住 10 分钟不退出（吊床式 setTimeout），runBounded 应在 timeout+grace 内把它杀掉。
	timedOut, _ := runBounded(nodePath, []string{"-e", "setTimeout(()=>{}, 600000)"}, nil, 200, 200)
	if !timedOut {
		t.Fatal("卡死的子进程应被判定为超时")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("应在 timeout+grace 内返回，实际耗时 %s —— 说明强杀没生效", d)
	}
}

// TestRunBoundedNormalExitIsNotTimeout 正常退出的子进程不应被误判为超时（grace 不能吃掉正常收尾）。
func TestRunBoundedNormalExitIsNotTimeout(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("本机无 node，跳过")
	}
	timedOut, _ := runBounded(nodePath, []string{"-e", "console.error('bye'); process.exit(1)"}, nil, 5000, 500)
	if timedOut {
		t.Fatal("正常退出（即便非 0 码）不应标记为超时")
	}
}
