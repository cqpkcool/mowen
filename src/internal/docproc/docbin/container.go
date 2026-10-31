package docbin

import (
	"bytes"
	"fmt"
	"io"

	"github.com/richardlehane/mscfb"
)

// maxStream 单条流物化的字节上界（wordcraft crates/docbin/src/lib.rs:43）。
// 上界存在的理由不是「读得慢」而是畸形长度会把内存吃穿，而那份内容本来也渲染不完。
const maxStream = 1 << 30

// streams .doc 这间小仓库里读侧用得到的三条流：WordDocument 存正文与格式页（FKP），
// 0Table/1Table 存所有旁证结构的位置表，两条表流按 FIB 的一位选。
// 缺失的为 nil（用 nil 与「存在但为空」区分：io.ReadAll 对空流也给非 nil）。
type streams struct {
	word   []byte
	table0 []byte
	table1 []byte
}

// tableStream 按 FIB 的 fWhichTblStm 取表流，命名那条不在时退到另一条。
//
// 这一位在很多写入器手里是错的（wordcraft lib.rs:83-87 同口径）。退回去读出来的仍然是一份
// 能看的文档，而直接报「文件损坏」会把「这个文件到底能不能用」这个问题原样推回给用户。
func (s streams) tableStream(which1Table bool) []byte {
	first, other := s.table0, s.table1
	if which1Table {
		first, other = s.table1, s.table0
	}
	if first != nil {
		return first
	}
	if other != nil {
		return other
	}
	return []byte{}
}

// openStreams 展开复合文件并取出根目录下的三条流。
func openStreams(data []byte) (streams, error) {
	rd, err := mscfb.New(bytes.NewReader(data))
	if err != nil {
		return streams{}, fmt.Errorf("不是能读的 OLE2 复合文件：%v", err)
	}
	var out streams
	for {
		f, err := rd.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return streams{}, fmt.Errorf("复合文件的目录读不下去：%v", err)
		}
		// 只要根目录那层：嵌套存储里的同名流属于别的对象（嵌入的 OLE 部件），
		// 拿它当正文会读出另一份文档的内容。
		if f.FileInfo().IsDir() || len(f.Path) != 0 {
			continue
		}
		switch f.Name {
		case "WordDocument", "0Table", "1Table":
		default:
			continue
		}
		buf, err := readStream(f, f.Name)
		if err != nil {
			return streams{}, err
		}
		switch f.Name {
		case "WordDocument":
			out.word = buf
		case "0Table":
			out.table0 = buf
		case "1Table":
			out.table1 = buf
		}
	}
	if out.word == nil {
		return streams{}, fmt.Errorf("这不是 Word 97-2003 文档：复合文件里没有 WordDocument 流")
	}
	return out, nil
}

// readStream 整条读出。多读一字节让超界的流由长度判断判掉，
// 而不是在这里悄悄截断——截断后的 FIB 会读出一堆全零的结构位置。
func readStream(r io.Reader, name string) ([]byte, error) {
	buf, err := io.ReadAll(io.LimitReader(r, maxStream+1))
	if err != nil {
		return nil, fmt.Errorf("%s 流读不下去：%v", name, err)
	}
	if int64(len(buf)) > maxStream {
		return nil, fmt.Errorf("%s 流超过 %d 字节上界（实测 %d 字节），拒读", name, maxStream, len(buf))
	}
	return buf, nil
}
