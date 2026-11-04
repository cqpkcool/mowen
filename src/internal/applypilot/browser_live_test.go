package applypilot

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/subproc"
)

// TestPlaywrightDriver_LiveAgainstBoard 真起一次浏览器，把整趟投递打到一张真表单上。
//
// 缺省 Skip：包测试不许依赖 node／浏览器／端口（否则整仓 CI 在没装这些的机器上恒红）。
// 打开方式是 MOWEN_APPLYPILOT_LIVE=1 + MOWEN_APPLYPILOT_LIVE_BOARD=<假看板基址>，
// 与 e2e/run_workflow.sh 第 15 节共用同一枚看板形状（见 e2e/fake_board.js）。
//
// 这一条存在的原因是「脚本形状对」与「这台机器真起得来」是两件事：
// 变异台账能钉住 require 的先后顺序，钉不出 node 在真实目录下报的那一句。
// 所以失败时这里打的是 node 的**全文输出**（不经过 withNodeOutput 那 200 rune 的尾巴）。
func TestPlaywrightDriver_LiveAgainstBoard(t *testing.T) {
	if os.Getenv("MOWEN_APPLYPILOT_LIVE") != "1" {
		t.Skip("需要本机 node + 浏览器 + 一枚真表单看板，显式设 MOWEN_APPLYPILOT_LIVE=1 才跑")
	}
	base := strings.TrimRight(os.Getenv("MOWEN_APPLYPILOT_LIVE_BOARD"), "/")
	if base == "" {
		t.Fatal("MOWEN_APPLYPILOT_LIVE_BOARD 没给（例：http://127.0.0.1:8360）")
	}
	resume := os.Getenv("MOWEN_APPLYPILOT_LIVE_RESUME")
	if resume == "" {
		f := t.TempDir() + "/resume.md"
		if err := os.WriteFile(f, []byte("# probe candidate\n"), 0o600); err != nil {
			t.Fatalf("写探针简历：%v", err)
		}
		resume = f
	}

	d := NewPlaywrightDriver()
	// 换成一份「把全文记进测试日志」的执行器：脚本、路径、退出码都原样打出来。
	d.WithRunner(func(ctx context.Context, name string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		subproc.NoConsole(cmd)
		cmd.WaitDelay = 3 * time.Second
		out, err := cmd.CombinedOutput()
		t.Logf("spawn: %s %v", name, strings.Join(args, " "))
		t.Logf("node 全文输出：%s", string(out))
		return out, err
	})

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	greenhouse := PlanFor(JobPosting{Source: "greenhouse"})
	if err := d.Open(ctx, base+"/jobs/9001"); err != nil {
		t.Fatalf("Open: %v", err)
	}
	// 逐格填：与 deliver 同一顺序、同一份计划，值由这份探针的档案给（不引装配，只证引擎）。
	c := &Candidate{Name: "zhang san", Email: "probe@example.com", Phone: "13800000000"}
	for _, f := range greenhouse.Fields {
		v := f.Value(c)
		if v == "" {
			continue
		}
		if err := d.FillSelector(ctx, f.Selector, v); err != nil {
			t.Fatalf("FillSelector(%s): %v", f.Selector, err)
		}
	}
	if greenhouse.Upload != "" {
		if err := d.UploadFile(ctx, greenhouse.Upload, resume); err != nil {
			t.Fatalf("UploadFile: %v", err)
		}
	}
	if err := d.SubmitPlan(ctx, greenhouse.Submit, greenhouse.Success); err != nil {
		t.Fatalf("真投递失败：%v", err)
	}
}
