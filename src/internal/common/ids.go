package common

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"sync/atomic"
	"time"
)

// 短 ID 生成器：时间有序 + 随机后缀，便于按 id 粗略排序与人工辨识。
// 与 Java 版格式一致：<prefix>-<millis base36><seq base36><6位随机 hex>

var idSeq atomic.Int64

// IDOf 生成带前缀的短 ID。
func IDOf(prefix string) string {
	t := time.Now().UnixMilli()
	n := idSeq.Add(1) & 0xffff
	var buf [3]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// 随机源失败时退化为时间纳秒，保证仍然唯一
		nano := time.Now().UnixNano()
		buf[0] = byte(nano)
		buf[1] = byte(nano >> 8)
		buf[2] = byte(nano >> 16)
	}
	return prefix + "-" + strconv.FormatInt(t, 36) + strconv.FormatInt(n, 36) + hex.EncodeToString(buf[:])
}

// IDWorker 生成 worker ID。
func IDWorker() string { return IDOf("w") }

// IDSession 生成会话 ID。
func IDSession() string { return IDOf("s") }

// IDMessage 生成消息 ID。
func IDMessage() string { return IDOf("m") }

// IDTrace 生成调用追踪 ID。
func IDTrace() string { return IDOf("t") }

// DefaultSession worker 的默认会话 id（惰性生成，稳定可推导）。
//
// 关键约束：生产端 resolveSession 与消费端 sessionIdOf 必须解析到同一会话，
// 因此该 id 必须是纯函数而非随机生成。
func DefaultSession(workerID string) string { return "default-" + workerID }
