package impl

// describeErr 的越权那一格：把**真沙箱**抛出的错误喂进分类器，验模型确实收到可纠偏的人话。
//
// 两端共用一个常量（services.SandboxRejectPrefix），所以这里不能用字面量造错误——
// 造出来的串与产品码无关，改了措辞这一格照样绿。走真 Resolve 才钉得住两处改动同批落地。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/tool/services"
)

func TestDescribeErrTurnsSandboxRejectionIntoCorrectableHint(t *testing.T) {
	base := t.TempDir()
	wd := filepath.Join(base, "ws")
	if err := os.MkdirAll(wd, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := services.New(wd, "", "", nil, nil, nil)
	ctx.SetWorkRoot(filepath.Join(base, "work"))
	elsewhere := filepath.Join(base, "secret.txt")

	_, err := ctx.Resolve(elsewhere)
	if err == nil {
		t.Fatal("夹具路径本该被沙箱拒掉，这一格就没东西可分类了")
	}
	hint := describeErr(err)
	if !strings.Contains(hint, "路径越权") {
		t.Errorf("越权错误没被分类成人话，模型收到的是原始串：%q", hint)
	}
	if !strings.Contains(err.Error(), services.SandboxRejectPrefix) {
		t.Errorf("沙箱自己的消息没带那段字样（分类器靠它认）：%v", err)
	}
}
