// .xls 的容器：一间复合文件（[MS-CFB]），正文住在 Workbook 流里。
//
// 这一层只解决「把那条流整段拿到手」，不认识任何 BIFF 记录。
package sheetproc

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"github.com/richardlehane/mscfb"
)

// biffMaxStream 单条流物化的字节上界，与 docbin 那条同尺（1 GiB）。
// 上界不是为了读得快，是畸形长度会把内存吃穿，而那份内容本来也画不完。
const biffMaxStream = 1 << 30

// workbookStreamNames Workbook 流的本名与 BIFF2/3 时代那个短名。
//
// 先 Workbook 后 Book：Excel 4.x 写 "Book"，97-2003 一律写 "Workbook"，
// 两者不会同时出现，但都出现在「这是 .xls」的判据里，少认一个就是少一类能开的文件。
var workbookStreamNames = []string{"Workbook", "Book"}

// encryptionStreamNames 加密工作簿才会有的流名（MS-OFFCRYPTO 的两代封装）。
//
// 单独列出来只为一件事：加密件读不出正文时，话说清「是加密，不是损坏」。
// 把密码这条路走下去不在这一族的承诺里——解 RC4/AES 得另造一套 CryptoAPI。
var encryptionStreamNames = []string{
	"EncryptedDocumentStream", // Office 2003 及更早的「加密文档」封装
	"EncryptedNativeStream",   // 同一代的另一种封装
	"PerfectConvergenceOptionalInfo",
}

// biffContainer 一间打开的复合文件里，画一张表用得着的那几条流。
type biffContainer struct {
	workbook  []byte // 全部 BIFF 记录住在这条流里
	name      string // 上面那两条本名里实际命中的那条，进拒绝语用
	encrypted bool   // 只见到加密流：正文一条都没有
}

// openContainer 展开复合文件，取出 Workbook（或 Book）流。
//
// 只要根目录那一层：嵌套存储里是嵌入的 OLE 部件，拿它的同名流当正文会读出另一张表。
func openContainer(data []byte) (*biffContainer, error) {
	rd, err := mscfb.New(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("不是能读的 OLE2 复合文件（.xls 的容器就是它）：%v", err)
	}
	out := &biffContainer{}
	sawEncrypted := false
	for {
		f, nerr := rd.Next()
		if nerr == io.EOF {
			break
		}
		if nerr != nil {
			return nil, fmt.Errorf("复合文件的目录读不下去：%v", nerr)
		}
		if f.FileInfo().IsDir() || len(f.Path) != 0 {
			continue
		}
		for _, want := range workbookStreamNames {
			if f.Name == want && out.workbook == nil {
				buf, rerr := readBiffStream(f, want)
				if rerr != nil {
					return nil, rerr
				}
				out.workbook, out.name = buf, want
			}
		}
		for _, enc := range encryptionStreamNames {
			if f.Name == enc {
				sawEncrypted = true
			}
		}
	}
	if out.workbook == nil {
		if sawEncrypted {
			out.encrypted = true
			return out, fmt.Errorf("这份 .xls 是加密的：这一族不解密码，请在 Excel 里另存一份不加密的")
		}
		return nil, fmt.Errorf("这不是 Excel 97-2003 工作簿：复合文件里没有 %s 流",
			joinNames(workbookStreamNames))
	}
	return out, nil
}

// readBiffStream 整条读出。多读一字节让超界的流由长度判断判掉，而不是悄悄截断——
// 截断后的 Workbook 会读出一堆位置错乱的记录，症状是页面上冒出一张面目全非的表。
func readBiffStream(r io.Reader, name string) ([]byte, error) {
	buf, err := io.ReadAll(io.LimitReader(r, biffMaxStream+1))
	if err != nil {
		return nil, fmt.Errorf("%s 流读不下去：%v", name, err)
	}
	if int64(len(buf)) > biffMaxStream {
		return nil, fmt.Errorf("%s 流超过 %d 字节上界（实测 %d 字节），拒读", name, biffMaxStream, len(buf))
	}
	return buf, nil
}

// joinNames 把一份清单摊成「a / b」这样的人话，拒绝语与说明语共用。
func joinNames(a []string) string { return strings.Join(a, " / ") }
