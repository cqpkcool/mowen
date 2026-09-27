//go:build windows

package autostart

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows/registry"
)

// regHandle 是注册表键在本包用到的那一小面。之所以抽出来：一台机器只有一个
// HKCU\...\Run，测试往里写就是改开发机的登录项，所以整套读写删逻辑对着这个口
// 用假键测（见 store_windows_test.go），真 API 只在 openRunKey 这一小段里出现。
//
// 写值只经 SetStringValue（REG_SZ）。不能用 SetExpandStringValue：那种类型会在读取时
// 展开 %VAR%，安装路径里出现一个看起来像变量的片段就会悄悄起在别处。
type regHandle interface {
	GetStringValue(name string) (string, uint32, error)
	SetStringValue(name, value string) error
	DeleteValue(name string) error
	Close() error
}

// storeFor 在本平台上只认注册表这一种介质；别的 Kind 是「方案不是给这台机器生成的」。
func storeFor(kind string) store {
	if kind != KindRegistry {
		return unsupportedStore{kind: kind, why: "windows 上的开机自启只走注册表 Run 键"}
	}
	return &registryStore{open: openRunKey}
}

func openRunKey(path string) (regHandle, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return nil, fmt.Errorf("打开注册表 HKCU\\%s 失败: %w", path, err)
	}
	return k, nil
}

type registryStore struct {
	open func(path string) (regHandle, error)
}

func (s *registryStore) Save(p Plan) error {
	k, err := s.open(p.Path)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.SetStringValue(p.Value, p.Content); err != nil {
		return fmt.Errorf("写入注册表值 HKCU\\%s\\%s 失败: %w", p.Path, p.Value, err)
	}
	return nil
}

func (s *registryStore) Lookup(p Plan) (string, bool, error) {
	k, err := s.open(p.Path)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", false, nil // 键本身不在 = 没有登记项
		}
		return "", false, err
	}
	defer k.Close()
	v, _, err := k.GetStringValue(p.Value)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("读取注册表值 HKCU\\%s\\%s 失败: %w", p.Path, p.Value, err)
	}
	return v, true, nil
}

func (s *registryStore) Remove(p Plan) error {
	k, err := s.open(p.Path)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(p.Value); err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil // 重复禁用不是错误
		}
		return fmt.Errorf("删除注册表值 HKCU\\%s\\%s 失败: %w", p.Path, p.Value, err)
	}
	return nil
}
