//go:build unix

package autostart

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// fileStore 落 plist（darwin）和 .desktop（linux）—— 两者都只是「往一个已知路径写一段文本」。
type fileStore struct{}

func storeFor(kind string) store {
	switch kind {
	case KindLaunchAgent, KindAutostartDir:
		return fileStore{}
	}
	return unsupportedStore{kind: kind, why: "unix 上的开机自启只写在用户目录下的文件里"}
}

func (fileStore) Save(p Plan) error {
	if err := os.MkdirAll(filepath.Dir(p.Path), 0o755); err != nil {
		return fmt.Errorf("创建 %s 的父目录失败: %w", p.Path, err)
	}
	if err := os.WriteFile(p.Path, []byte(p.Content), 0o644); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", p.Path, err)
	}
	return nil
}

func (fileStore) Lookup(p Plan) (string, bool, error) {
	data, err := os.ReadFile(p.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("读取 %s 失败: %w", p.Path, err)
	}
	return string(data), true, nil
}

func (fileStore) Remove(p Plan) error {
	if err := os.Remove(p.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("删除 %s 失败: %w", p.Path, err)
	}
	return nil
}
