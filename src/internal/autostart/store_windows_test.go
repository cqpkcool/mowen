//go:build windows

package autostart

import (
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// 这些用例把 registryStore 的读写删对着假注册表键测完：一台机器只有一个
// HKCU\...\Run，测试往里写就是改开发机的登录项，所以真 API 一次都不碰。

type fakeKey struct {
	vals    map[string]string
	opens   int
	sets    int
	closes  int
	getErr  error
	setErr  error
	delErr  error
	openErr error
}

func newFakeKey() *fakeKey { return &fakeKey{vals: map[string]string{}} }

func (f *fakeKey) GetStringValue(name string) (string, uint32, error) {
	if f.getErr != nil {
		return "", 0, f.getErr
	}
	v, ok := f.vals[name]
	if !ok {
		return "", 0, registry.ErrNotExist
	}
	return v, registry.SZ, nil
}

func (f *fakeKey) SetStringValue(name, value string) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.sets++
	f.vals[name] = value
	return nil
}

func (f *fakeKey) DeleteValue(name string) error {
	if f.delErr != nil {
		return f.delErr
	}
	if _, ok := f.vals[name]; !ok {
		return registry.ErrNotExist
	}
	delete(f.vals, name)
	return nil
}

func (f *fakeKey) Close() error {
	f.closes++
	return nil
}

// storeWith 造一个对着假键工作的 store：openRunKey 被换掉，真注册表全程不碰。
func storeWith(k *fakeKey, openErr error) *registryStore {
	return &registryStore{open: func(string) (regHandle, error) {
		if openErr != nil {
			return nil, openErr
		}
		k.opens++
		return k, nil
	}}
}

func registryPlan() Plan {
	return Plan{Kind: KindRegistry, Path: runKeyPath, Value: Label, Content: `"C:\s.exe" --rootDir=C:\d`}
}

func TestRegistryStoreRoundTrip(t *testing.T) {
	k := newFakeKey()
	s := storeWith(k, nil)
	p := registryPlan()

	if _, ok, err := s.Lookup(p); ok || err != nil {
		t.Fatalf("空键应报「未登记且无错」: ok=%v err=%v", ok, err)
	}
	if err := s.Save(p); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if k.vals[Label] != p.Content {
		t.Errorf("值名或内容不对: %v", k.vals)
	}
	if k.sets != 1 {
		t.Errorf("应只写一次值: %d", k.sets)
	}
	raw, ok, err := s.Lookup(p)
	if err != nil || !ok || raw != p.Content {
		t.Fatalf("回读不一致: raw=%s ok=%v err=%v", raw, ok, err)
	}
	if err := s.Remove(p); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, ok, _ := s.Lookup(p); ok {
		t.Error("删除后仍读得到")
	}
	// 每开一次句柄都要关掉：漏关就是往登录进程里留一个永不释放的注册表句柄。
	// 数「开=关」而不是钉一个固定次数，免得加一次读就把这条测成假红。
	if k.opens != k.closes || k.opens == 0 {
		t.Errorf("句柄没配平: opens=%d closes=%d", k.opens, k.closes)
	}
}

func TestRegistryStoreRepeatedRemoveIsQuiet(t *testing.T) {
	s := storeWith(newFakeKey(), nil)
	if err := s.Remove(registryPlan()); err != nil {
		t.Errorf("本来就没登记，重复禁用不该报错: %v", err)
	}
}

func TestRegistryStoreMissingKeyMeansUnregistered(t *testing.T) {
	s := storeWith(nil, registry.ErrNotExist)
	if _, ok, err := s.Lookup(registryPlan()); ok || err != nil {
		t.Errorf("键不存在=未登记: ok=%v err=%v", ok, err)
	}
	if err := s.Remove(registryPlan()); err != nil {
		t.Errorf("键不存在时撤销应无事发生: %v", err)
	}
	// 但 Save 不能静默新建一个键：Run 键必然存在，打不开就是真出问题了
	if err := s.Save(registryPlan()); err == nil {
		t.Error("打不开键时不该报成功")
	}
}

func TestRegistryStoreRealErrorsPropagate(t *testing.T) {
	p := registryPlan()

	perm := errors.New("Access is denied.")
	s := storeWith(newFakeKey(), perm)
	if _, ok, err := s.Lookup(p); !errors.Is(err, perm) || ok {
		t.Errorf("打开失败要冒泡: %v", err)
	}
	if err := s.Save(p); err == nil {
		t.Error("Save 打不开键不该成功")
	}

	k := newFakeKey()
	k.setErr = errors.New("注册表只读")
	if err := storeWith(k, nil).Save(p); err == nil || !strings.Contains(err.Error(), runKeyPath) {
		t.Errorf("写失败要带上位置: %v", err)
	}

	k2 := newFakeKey()
	k2.getErr = errors.New("值类型不对")
	if _, _, err := storeWith(k2, nil).Lookup(p); err == nil {
		t.Error("非 ErrNotExist 的读失败必须冒泡，不能当成未登记")
	}

	k3 := newFakeKey()
	k3.delErr = errors.New("拒绝访问")
	if err := storeWith(k3, nil).Remove(p); err == nil {
		t.Error("删失败必须冒泡")
	}
}

// 这几条是产品对外形状：用户/文档会照着它们在注册表编辑器里找那一行。
func TestRegistryLocationIsTheCurrentUserRunKey(t *testing.T) {
	if runKeyPath != `Software\Microsoft\Windows\CurrentVersion\Run` {
		t.Errorf("Run 键路径变了: %s", runKeyPath)
	}
	if Label != "Mowen" {
		t.Errorf("登记名变了: %s", Label)
	}
	p, err := buildWindowsPlan(Target{GOOS: "windows"}, winEntry())
	if err != nil {
		t.Fatalf("buildWindowsPlan: %v", err)
	}
	if p.Path != runKeyPath || p.Value != Label {
		t.Errorf("方案落点不对: path=%s value=%s", p.Path, p.Value)
	}
	// 必须写在 HKCU（当前用户）而不是 HKLM：后者要管理员权限、还会影响别的账户
	if !strings.Contains(p.Location, "HKCU") || strings.Contains(p.Location, "HKLM") {
		t.Errorf("该落在 HKCU: %s", p.Location)
	}
}

// 静态钉：写值只能经 SetStringValue（REG_SZ）。假键对不上真 API 的类型选择，
// 换成 SetExpandStringValue 后本包测试会全绿，而开机起的却是被展开过 %VAR% 的另一条路径。
func TestRegistryWritesPlainSz(t *testing.T) {
	src, err := os.ReadFile("store_windows.go")
	if err != nil {
		t.Fatalf("读自身源码失败: %v", err)
	}
	var code strings.Builder
	for _, line := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue // 注释里提到这两个名字是解释，不是调用
		}
		code.WriteString(line)
		code.WriteByte('\n')
	}
	body := code.String()
	if strings.Contains(body, "SetExpandStringValue(") {
		t.Error("注册表值不该写成 REG_EXPAND_SZ（读取时会展开 %VAR%）")
	}
	if !strings.Contains(body, "k.SetStringValue(") {
		t.Error("没走 SetStringValue")
	}
	if !strings.Contains(body, "registry.QUERY_VALUE|registry.SET_VALUE") {
		t.Error("打开 Run 键要同时带读与写权限：只申请 SET_VALUE 时回读会失败")
	}
}
