// Package wordfix 收口一件事：把「生成的 .docx 用本机 Word 打开时弹一句
// 『该文档包含的域可能引用了其他文件，是否更新该文档中的这些域？』」从交付件里消掉。
//
// 病根在域上，不在包上：目录（TOC）的条目与页码只能由排版引擎算出来，本仓写入侧不猜页码
// （见 docproc/impl 的 tocPara 头注），于是把域标成「脏」（w:dirty="true"）交给 Word
// 在打开时自己算。而 Word 对脏域的处理方式就是问用户一句要不要更新——用户看到的那句弹窗。
// 两条路只能选一条：
//   - 去掉 dirty：零弹窗，但目录永远停在「（目录由 Word 生成：引用 ▸ 更新目录）」那一行提示上，
//     想要条目就得自己去「引用 ▸ 更新目录」；
//   - 让 Word 先替我们刷新一次再存回（本包）：交付件打开时零弹窗，且目录已经是成品条目与页码。
//
// 2026-10-20 用户裁定走第二条（原文：「生成后本机 Word 收尾」）。
//
// 一条硬约束：**收尾失败必须等于什么都没发生**。所以整条路都跑在临时副本上——
// Word 没装、被占用、崩了、超时，原文件一个字节都不动，那份文件仍旧是「带脏域的正常文件」，
// 用户打开时照旧弹一次、点「是」就有目录。宁可退回旧观感，也不许交出一份半成品。
package wordfix

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
)

// log 收尾是一条后台支路：调用方只看 Outcome，细节（为什么没做、卡在哪一步）进日志。
var log = common.LogOf("WordFix")

// envSwitch 收尾的总开关（off/0/no 关闭）。
//
// 存在的唯一理由是测试：这一支要拉起本机 Word，既慢又会把「域刷新前」的产物换成「刷新后」的
// 产物，而写入侧那几条围栏钉的正是刷新**前**的 XML（dirty 标记、缓存结果那句话）。
// 它们用 t.Setenv 把自己摘出去，于是同一份代码在两个口径下各被钉一次：
// 写入本身（关掉收尾）与收尾的效果（wordfix 自己的用例）。
const envSwitch = "MOWEN_WORD_FINISH"

// dirtyMark 域被标脏的那个属性。我们自己的写入侧写它，Word 刷新完会抹掉它。
//
// 只认这个字面量而不去解析 XML：它是包内唯一会触发「打开时问一句」的标记，
// 而 Word 存出来的写法永远是 w:dirty="true"（属性顺序不影响这一条）。
var dirtyMark = []byte(`w:dirty="true"`)

// Outcome 一次收尾的结果。
//
// Note 是一句给人看的话（进日志）；Err 非空表示「试过了但失败」——此时原文件没被动过。
// Applied=false 且 Err=nil 是常态：没有待刷新的域、或者本机没有 Word，都不算错。
type Outcome struct {
	Applied bool
	Note    string
	Err     error
}

// refresh 真正动手刷域的那一段（默认走本机 Word，见 wordfix_windows.go）。
//
// 抽成变量只为一件事：让「Word 失败时原文件一个字节都不许动」这条能被任何机器钉住，
// 而不必真的去弄坏一台机器上的 Office，也不必让用例的结论取决于这台机器装没装 Word。
var refresh = refreshFields

// Finish 给一份刚写好的 .docx 收尾：里面有脏域就用本机 Word 刷新一次并回存。
//
// 调用点只有一个（doc_write 写完那一刻），参数是刚写完的绝对路径。
// 三种「不做」都返回 Applied=false 且不报错：文件里没有脏域（正常文档）、开关被关掉、
// 本机没有 Word。真正失败（Word 打不开/存不回/超时）才带 Err 回来，且原文件必然未被改动。
func Finish(path string) Outcome {
	if switchedOff() {
		return Outcome{Note: "收尾已按 " + envSwitch + " 关闭"}
	}
	// 路径必须是绝对的：Word 按**它自己的**当前目录解释相对路径，拿相对路径去 Open 只会回一句
	// 「找不到您的文件」——功能看着装上、其实一次都没生效。调用方给的是绝对路径也要过这一道，
	// 因为这条路的代价只是一次 Clean。
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	} else {
		return Outcome{Note: "路径解析失败", Err: err}
	}
	parts, err := dirtyParts(path)
	if err != nil {
		return Outcome{Note: "读不出这份文件的包结构", Err: err}
	}
	if len(parts) == 0 {
		// 没有脏域＝打开时 Word 一句都不会问，收尾没有可做的事（也就不用去找 Word）。
		return Outcome{Note: "没有待刷新的域"}
	}
	// 临时副本与原件同目录（同卷才有意义的重命名语义），后缀取一个不会被用户误解的名字：
	// 它只活几秒，成功回存后立刻删掉；失败时也删，绝不把半成品留在工作目录里让人打开。
	tmp := path + ".wfix.docx"
	if err := copyFile(path, tmp); err != nil {
		return Outcome{Note: "复制不出收尾用的临时副本", Err: err}
	}
	if err := refresh(tmp); err != nil {
		os.Remove(tmp)
		return Outcome{Note: "本机 Word 收尾失败（原文件未改动）", Err: err}
	}
	// 回存前先验一遍：Word 那条路可能「跑通了但没刷新」（宏安全策略、域锁定等），
	// 也顺手挡住存到一半的包。脏标记还在就不替换——替换了等于白跑一趟还多改一次文件时间。
	left, err := dirtyParts(tmp)
	if err != nil {
		os.Remove(tmp)
		return Outcome{Note: "Word 存回来的包读不了", Err: err}
	}
	if len(left) > 0 {
		os.Remove(tmp)
		return Outcome{Note: "Word 存回来之后仍有脏域（" + strings.Join(left, "、") + "），原文件未改动"}
	}
	pkg, err := os.ReadFile(tmp)
	if err != nil {
		os.Remove(tmp)
		return Outcome{Note: "读不出 Word 存回来的那一份", Err: err}
	}
	// Word 每次 Save 都会把自己的「最后修改者」写进 docProps/core.xml（就是本机的 Windows 账号名）。
	// 收尾是我们的实现细节，不该在用户的交付件上署名——抹掉这一枚元素再回存。
	// 抹不动就按 Word 原样回存：署名比「目录不能用」轻得多。
	if cleaned, hit, err := stripLastModifiedBy(pkg); err != nil {
		log.Warnf("抹掉「最后修改者」失败，按 Word 原样回存：%v", err)
	} else if hit {
		pkg = cleaned
	}
	if err := replaceFile(path, pkg); err != nil {
		os.Remove(tmp)
		return Outcome{Note: "回存替换失败（原文件未改动）", Err: err}
	}
	os.Remove(tmp)
	return Outcome{Applied: true, Note: "已用本机 Word 刷新域并回存（" + strings.Join(parts, "、") + "）"}
}

// dirtyParts 包里哪些部件带着脏域。
//
// 扫 word/ 下所有 .xml 而不只是正文：页眉页脚（word/header*.xml、footer*.xml）里的页码域
// 一样会把那句弹窗招出来，只看 document.xml 会漏掉一半。
func dirtyParts(path string) ([]string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	var parts []string
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "word/") || !strings.HasSuffix(f.Name, ".xml") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		if bytes.Contains(b, dirtyMark) {
			parts = append(parts, f.Name)
		}
	}
	return parts, nil
}

// copyFile 逐字节复制一份（收尾的隔离层，见包头注）。
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

// replaceFile 用收尾后的整包字节盖掉原件：先整包读进内存再写，不采用「删了再改名」——
// 那两步之间有一段原文件不存在的时间，正好崩在这儿就是用户的文件凭空消失。
// 写盘走 common.WriteFile（超长路径在 Windows 上要加 \\?\ 前缀才能落）。
func replaceFile(path string, data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("收尾后的文件是空的")
	}
	perm := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		perm = st.Mode().Perm()
	}
	return common.WriteFile(path, data, perm)
}

// corePath 装文档属性的部件，「最后修改者」住在这一枚里。
const corePath = "docProps/core.xml"

// lastModifiedByOpen 不该留在交付件上的那一枚元素（Word 存回时按本机账号补的）。
var lastModifiedByOpen = []byte("<cp:lastModifiedBy")

// stripLastModifiedBy 把 Word 补的「最后修改者」从包里摘掉。
//
// 为什么要这么做：Word 每次 Save 都会往 docProps/core.xml 写
// <cp:lastModifiedBy>操作者机器的账号</cp:lastModifiedBy>，而用户把这份文档交出去时，
// 「属性 ▸ 详细信息」里就挂着这台机器的账号名。收尾是产品实现细节，不该在用户的文档上署名。
//
// 只重打一枚部件的内容，其余部件逐字节照抄；重打完先自检一遍（部件名单与每一枚的内容都与
// 原包一致，只有 core.xml 变了），自检不过就返回错，调用方按 Word 原样回存——
// 一份署名干净的文档不值得冒「包被重打坏了」的风险。
func stripLastModifiedBy(pkg []byte) ([]byte, bool, error) {
	zr, err := zip.NewReader(bytes.NewReader(pkg), int64(len(pkg)))
	if err != nil {
		return nil, false, err
	}
	// 先看要不要动：多数文档里根本没有这一枚，那就不必重打包（重打包本身是有代价的）。
	need := false
	for _, f := range zr.File {
		if f.Name != corePath {
			continue
		}
		b, err := zipBody(f)
		if err != nil {
			return nil, false, err
		}
		need = bytes.Contains(b, lastModifiedByOpen)
	}
	if !need {
		return pkg, false, nil
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		body, err := zipBody(f)
		if err != nil {
			return nil, false, err
		}
		if f.Name == corePath {
			body = cutElement(body, lastModifiedByOpen, []byte("</cp:lastModifiedBy>"))
		}
		// 表头按最小集合重建（名字/压缩方式/时间），不原样抄 f.FileHeader：它带着 CRC 与
		// 压缩后长度，喂给 Writer 会被当成「这枚已经写过了」而报错。
		w, err := zw.CreateHeader(&zip.FileHeader{Name: f.Name, Method: f.Method, Modified: f.Modified})
		if err != nil {
			return nil, false, err
		}
		if _, err := w.Write(body); err != nil {
			return nil, false, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, false, err
	}
	out := buf.Bytes()
	if err := samePackageExceptCore(pkg, out); err != nil {
		return nil, false, err
	}
	return out, true, nil
}

// cutElement 切掉 open 到 close 之间的那一整枚元素（含标签本身）。
//
// 找不到收尾标签就原样返回：半截切法会把 core.xml 变成坏 XML，而 Word 对坏属性部件的反应
// 是「文档已损坏」——比多一个署名严重得多。
func cutElement(b, open, close []byte) []byte {
	i := bytes.Index(b, open)
	if i < 0 {
		return b
	}
	j := bytes.Index(b[i:], close)
	if j < 0 {
		return b
	}
	end := i + j + len(close)
	out := make([]byte, 0, len(b)-(end-i))
	out = append(out, b[:i]...)
	return append(out, b[end:]...)
}

// zipBody 读一枚部件的全部字节。
func zipBody(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// samePackageExceptCore 重打包的自检：部件名单一模一样，除 core.xml 外每一枚逐字节相同。
//
// 这条自检是「重打包」这一步的唯一安全网：zip 的写法很多，只要有一枚部件在搬运中变了样
// （压缩方式、目录项、编码）就可能让某台机器上的 Word 判损坏，而那类故障只在用户打开时才现形。
func samePackageExceptCore(before, after []byte) error {
	a, err := zip.NewReader(bytes.NewReader(before), int64(len(before)))
	if err != nil {
		return fmt.Errorf("原包读不了：%w", err)
	}
	b, err := zip.NewReader(bytes.NewReader(after), int64(len(after)))
	if err != nil {
		return fmt.Errorf("重打包之后读不了：%w", err)
	}
	if len(a.File) != len(b.File) {
		return fmt.Errorf("部件数变了：%d → %d", len(a.File), len(b.File))
	}
	for i := range a.File {
		if a.File[i].Name != b.File[i].Name {
			return fmt.Errorf("第 %d 枚部件改名：%s → %s", i, a.File[i].Name, b.File[i].Name)
		}
		if a.File[i].Name == corePath {
			continue
		}
		x, err := zipBody(a.File[i])
		if err != nil {
			return err
		}
		y, err := zipBody(b.File[i])
		if err != nil {
			return err
		}
		if !bytes.Equal(x, y) {
			return fmt.Errorf("部件 %s 的内容被改动了", a.File[i].Name)
		}
	}
	return nil
}

// switchedOff 读总开关：只认明确的否定词，其余（含未设置）都算开着。
func switchedOff() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(envSwitch)))
	return v == "off" || v == "0" || v == "no" || v == "false"
}
