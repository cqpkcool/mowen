// 给工具层（internal/tool/impl）的那份 PSD 夹具：写盘一次、提交一份、此后只做漂移检查。
//
// 为什么工具层要拿真字节而不是自己拼：psd_read / psd_layer_export 量的正是
// 「读侧把这份文件看成什么样」，而夹具写侧只活在本包的 _test.go 里。
// 工具层自己再抄一份写侧，等于两处各自演进——那份抄的会漂，而漂了测试照绿。
//
// 重新生成：go test ./internal/imgproc/impl -run TestWriteToolPSDFixture -write
package impl

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var writeFixture = flag.Bool("write", false, "重新生成给工具层用的 PSD 夹具")

// toolFixturePath 夹具落在工具层自己的 testdata 下：谁用它谁拥有它。
func toolFixturePath() string {
	return filepath.Join("..", "..", "tool", "impl", "testdata", "sample_layers.psd")
}

func TestWriteToolPSDFixture(t *testing.T) {
	data := layerDoc(psdVersionPSD, compressionRaw, fullLayerSet()...).bytes(t)
	path := toolFixturePath()

	if *writeFixture {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("已写出 %s（%d 字节）", path, len(data))
		return
	}

	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("夹具不在了（%s）：跑 -run TestWriteToolPSDFixture -write 重新生成：%v", path, err)
	}
	// 逐字节，不是逐长度：写侧改了一个字节而工具层的期望没跟着改，就是那份漂移。
	if string(onDisk) != string(data) {
		t.Errorf("夹具与写侧生成的字节不一致（盘上 %d 字节 / 现生成 %d 字节）：要么夹具该重生成，要么工具层的期望已过期",
			len(onDisk), len(data))
	}
}
