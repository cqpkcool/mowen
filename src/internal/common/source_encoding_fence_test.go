package common

// 源文件编码的整类围栏：src/ 与 docs/ 里的每一份文本必须①能按 UTF-8 解码、
// ②不含 U+0080–U+009F 那一段字符。
//
// 为什么要这一条（#92，本机实测过的事故形状）：internal/filesnap/filesnap.go 在
// 3207bab 那一批被写成「UTF-8 字节再按 Latin-1 解释、再编码成 UTF-8」，连着套了**两层**。
// 结果那一份文件里 0 个正常汉字，而编译、测试、go vet 全都一声不吭 —— 于是
//   ① 全部注释成了乱码，人和后面的读源码围栏一起看不见它在说什么；
//   ② 更要紧的是**字符串字面量**一起坏了：`fmt.Errorf("git %s 超时（%ds）")` 落到屏幕与日志
//      上是「è¶æ¶」，用户排障时读到的就是那串东西。
// 这类损坏的判据不需要猜： mojibake 一定会产出 C1 区间（U+0080–U+009F）的字符，
// 而正常的中文、`·`、`—` 这些标点**全都落在那段之外**（实测：修完后全仓库 0 处；坏的那一份
// 是 2507 处 C1、14406 个非 ASCII 字符 —— 后面那个数说的是「整份都坏了」，判据读的只有前一个）。
// 所以这条判据既没有假阳性，也不需要维护一份黑名单文件。
//
// ②那一半顺手兜住另一类同族事故：文件被按 GBK 写出去（本机控制台就是 GBK），那种连 UTF-8
// 都解不开，判据①直接红。

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// encodingExt 是被扫的文本类型。只收**人和工具都会改**的那几类；
// 图片、二进制资产、以及 vendored 的第三方包不在射程内（它们本来就不是这份判据的靶子）。
var encodingExt = []string{".go", ".js", ".css", ".html", ".md", ".json", ".sql"}

// 两道失明闸门写成常量而不是 len(...)：拿清单自己当闸门，清单缩小时闸门跟着缩，
// 那种围栏不会喊瞎（同族教训见 mcp/impl 的 minTeardownFiles）。
const (
	// minEncodingFiles 是整批文本的下限。少到这个数说明扫描器看不见东西了（路径写错、
	// 目录改名、walk 选路被改），那时「一处坏字符都没有」这句结论是假的。
	minEncodingFiles = 500
	// minCjkFiles 是**含中文**的份数下限。这是这套判据最关键的一道：如果读到的每一份都是
	// 纯 ASCII，那「没有 C1 字符」可能只是因为根本没能把中文读出来。
	minCjkFiles = 300
)

// encodingSkippableDir 是任何判据都不该路过的目录名：vendored 第三方代码不归我们管，
// 构建产物与浏览器用户目录里躺着别人的文件。
func encodingSkippableDir(name string) bool {
	return name == ".git" || name == "node_modules" || name == "vendor" ||
		name == "build_tmp" || name == "dist" || name == "__pycache__"
}

// TestFenceSourceFilesAreReadableUTF8 整类判据：不许出现双重编码，也不许出现非 UTF-8 的源文件。
func TestFenceSourceFilesAreReadableUTF8(t *testing.T) {
	srcRoot, err := filepath.Abs("../..") // 用例的 cwd 是 src/internal/common，跳两级 = 模块根 src/
	if err != nil {
		t.Fatalf("定位模块根失败：%v", err)
	}
	// docs/ 在仓库根，不在模块根里：写路径的工具同样会碰它（#92 那批脚本就改过 docs）。
	// 两个根各自算相对路径，拿一个根去 Rel 另一个根下的文件会得到「..\docs\...」那种没法比的名字。
	roots := []string{srcRoot, filepath.Join(filepath.Dir(srcRoot), "docs")}
	extOK := map[string]bool{}
	for _, e := range encodingExt {
		extOK[e] = true
	}

	var scanned, withCJK int
	var broken, nonUTF8 []string
	for _, root := range roots {
		if fi, e := os.Stat(root); e != nil || !fi.IsDir() {
			t.Fatalf("扫描根 %s 不存在：这条围栏已经看不见东西了", root)
		}
		if e := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if encodingSkippableDir(d.Name()) {
					return fs.SkipDir
				}
				return nil
			}
			if !extOK[strings.ToLower(filepath.Ext(d.Name()))] {
				return nil
			}
			raw, e := os.ReadFile(p)
			if e != nil {
				t.Logf("读不到 %s：%v", p, e)
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			scanned++
			s, ok := decodeUTF8OrMark(raw)
			if !ok {
				nonUTF8 = append(nonUTF8, rel)
				return nil
			}
			var c1 int
			hasCJK := false
			for _, r := range s {
				if r >= 0x80 && r <= 0x9f {
					c1++
				} else if r >= 0x4e00 && r <= 0x9fff {
					hasCJK = true
				}
			}
			if hasCJK {
				withCJK++
			}
			if c1 > 0 {
				broken = append(broken, relWithCount(rel, c1))
			}
			return nil
		}); e != nil {
			t.Fatalf("扫描 %s 失败：%v", root, e)
		}
	}
	if scanned < minEncodingFiles {
		t.Fatalf("整批只扫到 %d 份文本文件（下限 %d）：扫描器已经看不见东西，那句「编码干净」不可信", scanned, minEncodingFiles)
	}
	if withCJK < minCjkFiles {
		t.Fatalf("扫到 %d 份文本却只有 %d 份含中文（下限 %d）：读源码这一环已经失效，判 C1 无从谈起", scanned, withCJK, minCjkFiles)
	}
	if len(nonUTF8) > 0 {
		t.Errorf("这些源文件连 UTF-8 都解不开（多半是按 GBK 写出去的，本机控制台就是 GBK）：\n  %s",
			strings.Join(nonUTF8, "\n  "))
	}
	if len(broken) > 0 {
		t.Errorf("这些文件里有 U+0080–U+009F 的字符，即双重编码的中文（#92 的形状）：注释与**报错文案**一起是乱码，"+
			"而编译与测试全程不会说话：\n  %s", strings.Join(broken, "\n  "))
	}
}

// decodeUTF8OrMark 只做一件事：把「解不开」与「解开了但有鬼字符」分开交回给调用方，
// 别让两种不同的故障在断言里混成一句。
func decodeUTF8OrMark(raw []byte) (string, bool) {
	return string(raw), utf8.Valid(raw)
}

func relWithCount(rel string, n int) string { return rel + "（" + strconv.Itoa(n) + " 处）" }
