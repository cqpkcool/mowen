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

// openRunKey 按调用方要的那一件事开键：access 由每个操作自己给，不在这里合并。
//
// 为什么不能一把掩码走三方（这是本轮改掉的）：Windows 在**开句柄那一步**就把请求的位一起
// 检查完，有一位不给就整个拒绝。所以读那一次多要的 SET_VALUE 不是「反正用不上」，
// 而是把读一起赔进去。本机实测的两种形状（scratch/wailsdep/t85/probe_mask_matrix.py，
// 每个掩码连开两次，全程只开键与列值、一个字节都不写）：
//   - HKLM\...\CurrentVersion\Run 与 HKLM\SOFTWARE\Microsoft\CTF：只要 QUERY 开键成、
//     QUERY|SET **开键即拒 winerror=5**。这就是「可读不可写」的那台机器的形状，只是它今天
//     长在 HKLM 上；HKCU\...\Run 被组策略或安全软件设成同一种形状是常见形态，不是边缘。
//   - HKCU 侧（Run 与 Explorer）：只要求写位时开键也成，但列值被拒 —— 读写要的位确实分开，
//     合并掩码两边都不干净。
//
// 落在第一种形状上的表现不是「启不了自启」，而是**读得出来的那一行被说成读不到**：
// 状态页与托盘各拿到一句「Access is denied」，而注册表里那一行一直读得出来。
//
// 写与删只要 SET_VALUE：RegSetValueEx 与 RegDeleteKeyValue 检查的正是 KEY_SET_VALUE 这一位。
// 这一格本机只验到「HKCU\Run 以 0x2 开键成功」，**没有验到真写进去**（包测试用假键，
// 假键不看 access；真 HKCU 那一跑要另一次点头）。它是台账里明写的未验，不是已验。
//
// 本包其它只读路径（tray/panel_windows.go 里查 App Paths 那一处）从来只申请 QUERY_VALUE，
// 合并掩码在这一处是全包唯一的例外。
func openRunKey(path string, access uint32) (regHandle, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, path, access)
	if err != nil {
		return nil, fmt.Errorf("打开注册表 HKCU\\%s 失败: %w", path, err)
	}
	return k, nil
}

type registryStore struct {
	open func(path string, access uint32) (regHandle, error)
}

func (s *registryStore) Save(p Plan) error {
	k, err := s.open(p.Path, registry.SET_VALUE)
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
	k, err := s.open(p.Path, registry.QUERY_VALUE)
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
	k, err := s.open(p.Path, registry.SET_VALUE)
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
