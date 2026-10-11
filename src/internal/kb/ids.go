package kb

import (
	"crypto/sha1"
	"encoding/hex"
	"path/filepath"
	"strconv"
	"strings"
)

// 本文件是「同一条数据在三个地方叫什么」的唯一出处。
//
// 为什么全部由内容/路径确定性推出而不是随机 ID：
//  1. 重灌同一篇文档必须落进同一批向量点 id，Qdrant 的 upsert 才会覆盖而不是翻倍（幂等）；
//  2. 节点上只填了一个目录路径，用户不该再关心库 id 长什么样；
//  3. 进程重启、库重建后 id 不变，台账与向量库能重新对上，不需要一次「全删重建」。

// BaseID 由 (workerID, 库名) 推出库 id。同一 worker 下同名库恒等。
func BaseID(workerID, name string) string {
	return "kb-" + sum16(joinKey(workerID, name))
}

// DefaultBaseName 库名那一格留空时，这个库叫什么：就是它指向的那份目录（归一成绝对路径、正斜杠、去尾斜杠）。
//
// 为什么按目录命名而不是一把固定的词（比如「默认知识库」）：BaseID(worker, name) 是台账主键，
// 固定词会让同一个员工下指向两个不同目录的配置共用一条台账，
// 后入库的那一次会把先入库的文档当成「磁盘上已消失」剪掉——那是静默抹数据。
// 按目录命名则结构与生就安全：同一份料不管被几颗节点、几块面板指到都是同一条账（多灌一次只是增量补灌），
// 两份不同的料各有一条账，谁也不会剪谁。
//
// 归一是为了「同一份料只有一条账」真成立：D:/docs、D:\docs、D:/docs/ 三种写法必须落到同一个名字，
// 否则换个分隔符就是另起一份台账，而向量库里躺着两份同样的料。
// 相对路径按进程 cwd 展开，与 resolveDir 那边同一口径——两头的绝对化必须一致，
// 否则库里存的源路径与台账上的库名会指到两个地方。
func DefaultBaseName(sourcePath string) string {
	p := strings.TrimSpace(sourcePath)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.ToSlash(filepath.Clean(p))
}

// DocID 由 (kbID, 绝对路径) 推出文档 id。同一目录下同名文件互不冲突（路径已含目录）。
func DocID(kbID, absPath string) string {
	return "d-" + sum16(joinKey(kbID, absPath))
}

// PointID 由 (kbID, docID, 块序号) 推出 Qdrant 点 id。
//
// Qdrant 只接受 UUID 或无符号整数，所以这里把摘要摆成 RFC 4122 的形状而不是裸 hex。
// 刻意不引 github.com/google/uuid：那会让它从间接依赖升成直接依赖，只为拼 36 个字符不值得。
// version 位与 variant 位按 4/10 号点法置好，否则 Qdrant 侧的 UUID 校验会拒。
func PointID(kbID, docID string, chunkIdx int) string {
	sum := sha1.Sum([]byte(joinKey(kbID, docID, strconv.Itoa(chunkIdx))))
	b := sum[:16]
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// ContentHash 文件内容摘要，增量入库的比对基准。
func ContentHash(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

// joinKey 用一枚不可能出现在路径/名字里的分隔符拼 key，避免
// ("ab","c") 与 ("a","bc") 撞出同一个 id。
func joinKey(parts ...string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "\x00"
		}
		out += p
	}
	return out
}

func sum16(key string) string {
	sum := sha1.Sum([]byte(key))
	return hex.EncodeToString(sum[:])[:16]
}
