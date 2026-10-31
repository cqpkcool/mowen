//go:build cgo

package onnx

// 本文件登记的是盘上那枚 icon_detect.onnx 的**出厂身份**。左右两侧分工先写清：
//   - 左值（字节哈希、task/names/imgsz/args、张量形状）每轮从模型文件现读，旧读数绝不当事实用；
//   - 右值才是抄进这张登记表的读数——它的全部意义就是「盘上必须还是这一份」，换模型时同批改它。
//
// 为什么形状围栏不够（yolo_model_fence_test.go 已经钉了张量名与 (1,5,8400)）：
// 形状只证明「这张图塞得进解码器」，不证明「这张图解的是图标」。一枚按人脸数据重训的
// 单类 YOLO 同样输出 (1,5,8400)，同样跑得通，同样每帧给出高置信度的框——而框的语义全错，
// 且没有任何一处会报错。桌面那一路（移动→点击）拿到的就是「自信地指错位置」。
// 导出元数据里的 task / names / imgsz / 那一份 args，是唯一能从文件本身读到的语义与假设。
//
// 三条登记纪律：
//  1. 判据一律现读模型文件（ort.GetModelMetadata + GetInputOutputInfo），两边互相作证：
//     类数 +4 必须等于输出通道数，imgsz 两维必须等于输入张量的静态高宽；
//  2. 只断言**解码器真吃的那些假设**（类数、尺寸、静态图、模型端不自带 NMS、非半精度），
//     opset / simplify / author 这些不喂任何代码路径的事实交给下面那格 sha256 兜；
//  3. 换模型必须同批改这张登记表（sha256 + 各元数据）。改错了立刻红，
//     而不是「旧判据悄悄匹配了新模型」——那正是本仓「陈旧物」那一族缺陷的形状。

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/engine"
	ort "github.com/yalue/onnxruntime_go"
)

// 盘上那枚模型的出厂登记。
//
// 2026-10-29 在本机现量：C:/Users/alen/AppData/Roaming/Nuphus/models/icon_detect.onnx
// （Ultralytics 8.3.70 导出的 YOLO11m，单类 icon，som_office/SOM 数据集训的）。
// 权重不在版本库里（.mowen/ 整目录被 gitignore，交付包也只铺 PP-OCR 三件套），
// 所以这份登记就是本仓关于这枚资产的唯一可查记录——文件换了你必须改这里。
const (
	yoloModelBytes  = 80305670
	yoloModelSHA256 = "c0d3d261e3368a5e51fe0d632c5d62e4bd4da489ac4b95fbbee450eb640e36fe"

	yoloModelTask      = "detect"
	yoloModelClassName = "icon"
	yoloModelFamily    = "YOLO11m"
)

// yoloModelOrSkip 取盘上模型并初始化 ort；没有模型时显式 Skip（按仓库纪律，不许静默绿）。
func yoloModelOrSkip(t *testing.T) string {
	t.Helper()
	p := iconModelPath()
	if p == "" {
		t.Skipf("本机没有 %s（可设 NUPHUS_MODELS_DIR 指向模型目录）—— 无模型可核对，本条不适用", iconModelFile)
	}
	if err := setupOrt(); err != nil {
		t.Fatalf("初始化 onnxruntime 失败：%v", err)
	}
	return p
}

// metaStrings 读出模型的全部自定义元数据（导出时由 ultralytics 写入的 python 字面量串）。
func metaStrings(t *testing.T, path string) map[string]string {
	t.Helper()
	m, err := ort.GetModelMetadata(path)
	if err != nil {
		t.Fatalf("读 %s 的元数据失败：%v", path, err)
	}
	defer m.Destroy()
	keys, err := m.GetCustomMetadataMapKeys()
	if err != nil {
		t.Fatalf("列元数据键失败：%v", err)
	}
	got := make(map[string]string, len(keys))
	for _, k := range keys {
		v, ok, err := m.LookupCustomMetadataMap(k)
		if err != nil {
			t.Fatalf("读元数据 %s 失败：%v", k, err)
		}
		if !ok {
			t.Errorf("元数据键 %s 报存在却查不到值", k)
			continue
		}
		got[k] = v
	}
	return got
}

// yoloClassNames 解出 names 那一项里的类名（形如 "{0: 'icon'}" 或 "{0: 'a', 1: 'b'}"）。
//
// 只取被引号包住的那几段：键是裸整数，值才是类名，所以「引号对数 = 类数」在这里成立。
func yoloClassNames(s string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`'([^']*)'`).FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

// pyFlatLiterals 把 "{'batch': 1, 'half': False, ...}" 这种扁平 python 字面量解成 map。
//
// 只解本仓实际吃的那一份 args：键值都是标量、分隔符固定为 ", "。嵌套结构不在登记范围内
// （出现了就该由 sha256 那格拦住，而不是由这里猜一种新解法）。
func pyFlatLiterals(s string) map[string]string {
	trimmed := strings.TrimSpace(s)
	trimmed = strings.TrimPrefix(trimmed, "{")
	trimmed = strings.TrimSuffix(trimmed, "}")
	out := map[string]string{}
	for _, part := range strings.Split(trimmed, ", ") {
		kv := strings.SplitN(part, ": ", 2)
		if len(kv) != 2 {
			continue
		}
		out[strings.Trim(kv[0], "'")] = strings.TrimSpace(kv[1])
	}
	return out
}

// TestYoloModelAssetIsTheRegisteredOne 盘上那枚字节与登记表逐字相同。
//
// 这一格兜的是所有「不被任何判据读取」的身份事实（哪一次导出、哪个 opset、谁训的）：
// 元数据判据全绿而字节换了，说明换进来的是另一枚导出，届时得先看清它改了哪些假设再改登记表。
func TestYoloModelAssetIsTheRegisteredOne(t *testing.T) {
	p := yoloModelOrSkip(t)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", p, err)
	}
	sum := sha256.Sum256(raw)
	t.Logf("模型 = %s（%d 字节）", p, len(raw))
	if len(raw) != yoloModelBytes {
		t.Errorf("模型尺寸 %d 与登记的 %d 不符：换过权重就得同步这张登记表（sha256 一并更新）",
			len(raw), yoloModelBytes)
	}
	if got := hex.EncodeToString(sum[:]); got != yoloModelSHA256 {
		t.Errorf("模型 sha256 = %s，登记的是 %s —— 形状与元数据都还可能被一枚同架构、"+
			"不同训练集的重导出骗过，只有字节哈希能钉住「就是这一份」", got, yoloModelSHA256)
	}
}

// TestYoloModelExportMetadataMatchesDecoderAssumptions 元数据里的假设与解码器吃的假设同源。
//
// 四条各拦一种「形状全对但语义已经变了」的换法，且都与张量信息互锁——
// 单独把判据或模型任何一边改掉都会红。
func TestYoloModelExportMetadataMatchesDecoderAssumptions(t *testing.T) {
	p := yoloModelOrSkip(t)
	meta := metaStrings(t, p)
	ins, outs, err := ort.GetInputOutputInfo(p)
	if err != nil {
		t.Fatalf("读 %s 的张量信息失败：%v", p, err)
	}
	if len(ins) != 1 || len(outs) != 1 {
		t.Fatalf("模型是 %d 入 %d 出，本包只按单入单出接线（先去改 preprocessYolo 与解码那段）", len(ins), len(outs))
	}

	// ① 任务种类：解码器读的是检测头那一种排布（cx/cy/w/h/conf + 每类一枚），
	//    换成 segment / pose / classify 的导出，通道排布整个不是那一回事。
	if got := meta["task"]; got != yoloModelTask {
		t.Errorf("导出任务 = %q，本包按 %q 解 —— 换任务时 (1,C,N) 那套读法全不成立", got, yoloModelTask)
	}

	// ② 类数与通道数互锁：DecodeYoloOutput 只读前 4 通道 + 第 5 通道置信度，
	//    所以「单类」既是登记事实也是解码前提；80 类 COCO 那一种会在这条与形状那条同时红。
	classes := yoloClassNames(meta["names"])
	if len(classes) != 1 || classes[0] != yoloModelClassName {
		t.Errorf("类名表 = %q（来自 %s），本包的解码器只认单类 %q —— "+
			"多类导出时第 5 通道不再是「是不是个目标」而是某一类的分数，框会成批丢失", classes, meta["names"], yoloModelClassName)
	}
	// rank 不是 3 就没有「通道」这一维可比，此时必须判死而不是跳过：跳过等于这条互锁
	// 从来没上，而它在文件里的注释却承诺「单独改任何一边都会红」。实测把旧条件反号，
	// 判据照样 PASS——本机 rank 恒为 3，所以那种写法杀不掉任何变异，只有结构上取消条件才修得掉。
	if len(outs[0].Dimensions) != 3 {
		t.Fatalf("输出维度是 %v，本包的解码与下面那条互锁都只认 (1,C,N) 那一种形状", outs[0].Dimensions)
	}
	if ch := int(outs[0].Dimensions[1]); ch != len(classes)+4 {
		t.Errorf("输出通道 %d 与「类数 %d + 4」不等 —— 元数据与张量形状两边有一边已经不是那枚模型",
			ch, len(classes))
	}

	// ③ 导出尺寸与输入张量、与本包铺张量那段同源：imgsz 是训练/导出时的尺寸，
	//    静态输入形状是它落进图里的证据，engine.YoloInputSize 是本包实际喂的那个数。
	dims := ins[0].Dimensions
	if len(dims) != 4 {
		t.Fatalf("输入维度 %v，本包按 NCHW 四维铺", dims)
	}
	for _, v := range strings.Split(strings.Trim(meta["imgsz"], "[]"), ",") {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			t.Fatalf("imgsz %q 解不出整数（第一项 %q）", meta["imgsz"], v)
		}
		if n != engine.YoloInputSize {
			t.Errorf("模型导出尺寸 imgsz=%s 与本包铺的 %d 不一致 —— 归一化与坐标还原都按 %d 算，"+
				"对不上时框会整体偏移或缩放，且一句错都不报", meta["imgsz"], engine.YoloInputSize, engine.YoloInputSize)
		}
	}
	// 高、宽两轴各自查：上面 imgsz 那一段只证「导出时想要这个数」，静态张量才证图里真的钉了它。
	// 动态维（<=0）只留证据不判死——那种导出会先被 ④ 的 dynamic=False 那一格拦住。
	for _, ax := range []struct {
		i    int // NCHW 里要核对的那一维下标：2=高、3=宽
		name string
	}{
		{2, "高"},
		{3, "宽"},
	} {
		v := dims[ax.i]
		if v <= 0 {
			t.Logf("输入张量的%s是动态的（%v）：静态图那一假设由上面的 dynamic 兜", ax.name, v)
			continue
		}
		if int(v) != engine.YoloInputSize {
			t.Errorf("输入张量%s是 %d，本包铺 %d —— 归一化与坐标还原都按 %d 算，对不上时整幅被拉伸且一句错都不报",
				ax.name, v, engine.YoloInputSize, engine.YoloInputSize)
		}
	}

	// ④ 导出参数里的三条正好对应本包三段代码：静态图（铺张量那段）、
	//    模型端不做 NMS（engine.NMSBoxes 已经做了一遍）、非半精度（喂的是 float32 张量）。
	args := pyFlatLiterals(meta["args"])
	for _, c := range []struct {
		key, want, breaks string
	}{
		{"dynamic", "False", "静态图：dims 里出现 -1 时 preprocessYolo 铺的 1x3x640x640 与解码读的 (1,C,N) 全不成立"},
		{"nms", "False", "本包自己筛（engine.NMSBoxes + YoloNmsIoUThreshold）；模型端再叠一次等于同一目标被两套阈值各删一遍"},
		{"half", "False", "前处理铺的是 float32 张量；半精度导出会在建会话时就形状/类型不匹配"},
	} {
		if got, ok := args[c.key]; !ok {
			t.Errorf("导出参数里没有 %s（args=%s）—— 这份登记吃的是没读到的假设", c.key, meta["args"])
		} else if got != c.want {
			t.Errorf("导出参数 %s=%s，登记的是 %s —— %s", c.key, got, c.want, c.breaks)
		}
	}

	// ⑤ 身份：描述里点名是哪一枚模型。它不参与任何计算，但换模型时这条是最先说清「换成了什么」的一句。
	if !strings.Contains(meta["description"], yoloModelFamily) {
		t.Errorf("描述 %q 里没有 %s —— 盘上这枚已经不是登记表里那枚了，请连 sha256 一起改",
			meta["description"], yoloModelFamily)
	}
	t.Logf("task=%s names=%s imgsz=%s args=%s", meta["task"], meta["names"], meta["imgsz"], meta["args"])
}
