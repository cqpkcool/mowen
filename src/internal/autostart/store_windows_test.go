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
	s, _ := storeRecording(k, openErr)
	return s
}

// storeRecording 与 storeWith 是同一件事，只是把「每一次开键要了哪些权限」带出来。
// 这条判据只能这么量：真注册表在测试里一次都不许碰（一台开发机只有一个 HKCU\...\Run），
// 而权限掩码是**传给 OpenKey 的那个参数**，换掉 open 就等于换掉了真 API 那一步。
func storeRecording(k *fakeKey, openErr error) (*registryStore, *[]uint32) {
	var asked []uint32
	s := &registryStore{open: func(_ string, access uint32) (regHandle, error) {
		asked = append(asked, access)
		if openErr != nil {
			return nil, openErr
		}
		if k != nil {
			k.opens++
			return k, nil
		}
		return nil, openErr
	}}
	return s, &asked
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

// 每个操作只为自己那一件事开权限（#85 的另一条腿）。
//
// 复现出来的形态：一台机器的 HKCU\...\Run 被组策略或安全软件设成「可读不可写」是**常见**形态，
// 不是边缘情况。旧接线在这种情况下读登录项会得到 ERROR_ACCESS_DENIED —— 不是「没登记」，
// 而是「读不到」，于是状态页与托盘各说一句「Access is denied」，而那个键读得出来。
// Windows 的规矩是开的这一步就按请求的每一位检查，有一位不给就整个拒绝，
// 所以多要的那一位 SET_VALUE 不是「反正用不上」，是把读也一起赔进去。
//
// 本机复现不了的那一半要说清：这台机器的 Run 键两种掩码都放行（scratch/wailsdep/t85/probe_mask.py
// 实测），所以这条缺陷的「被拒」面在本机只能拿 HKLM 上三处只读键证明掩码语义本身成立
// （只 QUERY 成功、带 SET 被拒 winerror=5），端到端那一格按未验记。
func TestEachOperationAsksOnlyForWhatItDoes(t *testing.T) {
	p := registryPlan()

	k := newFakeKey()
	s, asked := storeRecording(k, nil)
	if _, _, err := s.Lookup(p); err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if len(*asked) != 1 {
		t.Fatalf("一次读取开了 %d 次键（应为 1）：判据要的是「那一次要了什么」", len(*asked))
	}
	if (*asked)[0] != registry.QUERY_VALUE {
		t.Errorf("读取要的权限是 %#x，应为只要 QUERY_VALUE（%#x）：多要一位就把可读的键说成读不到", (*asked)[0], uint32(registry.QUERY_VALUE))
	}

	k2 := newFakeKey()
	s2, asked2 := storeRecording(k2, nil)
	if err := s2.Save(p); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if len(*asked2) != 1 || (*asked2)[0] != registry.SET_VALUE {
		t.Errorf("写入一次开了 %d 次键、要的是 %v：应为一次且只要 SET_VALUE 那一位", len(*asked2), *asked2)
	}

	k3 := newFakeKey()
	k3.vals[Label] = p.Content
	s3, asked3 := storeRecording(k3, nil)
	if err := s3.Remove(p); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	// 删值在 Windows 上查的正是 KEY_SET_VALUE 这一位，所以它与写入同一条；读那一位在这里多余。
	if len(*asked3) != 1 || (*asked3)[0] != registry.SET_VALUE {
		t.Errorf("删除一次开了 %d 次键、要的是 %v：应为一次且只要 SET_VALUE 那一位", len(*asked3), *asked3)
	}
}

// 静态钉：写值只能经 SetStringValue（REG_SZ）。假键对不上真 API 的类型选择，
// 换成 SetExpandStringValue 后本包测试会全绿，而开机起的却是被展开过 %VAR% 的另一条路径。
func TestRegistryWritesPlainSz(t *testing.T) {
	body := codeBodyOfStore(t)
	if strings.Contains(body, "SetExpandStringValue(") {
		t.Error("注册表值不该写成 REG_EXPAND_SZ（读取时会展开 %VAR%）")
	}
	if !strings.Contains(body, "k.SetStringValue(") {
		t.Error("没走 SetStringValue")
	}
}

// 静态钉：真 API 那一步不吃「合并好的掩码」。行为用例量的是三个操作各自要了什么，
// 这一条量的是**掩码是从调用方传下来的**：一旦 openRunKey 里又写死一份，
// 上面的用例照样全绿（假键不看 access），而真机上读的却是合并权限。
func TestOpenRunKeyTakesTheMaskFromItsCaller(t *testing.T) {
	body := codeBodyOfStore(t)
	i := strings.Index(body, "func openRunKey(")
	if i < 0 {
		t.Fatal("找不到 openRunKey：这一小段的形状换了，判据要一起改")
	}
	head := body[i:]
	if j := strings.Index(head, "\n}"); j > 0 {
		head = head[:j]
	}
	if !strings.Contains(head, "access uint32") {
		t.Error("openRunKey 不再收权限掩码：每个操作各要什么这件事回到了写死的那一侧")
	}
	if !strings.Contains(head, "registry.OpenKey(registry.CURRENT_USER, path, access)") {
		t.Error("OpenKey 那一句不再原样传下掩码：中间一旦合并，就又是一次读要两样权限")
	}
	if strings.Contains(head, "registry.SET_VALUE") {
		t.Error("openRunKey 里出现了 SET_VALUE：读那一支会被它一起要走")
	}
}

// codeBodyOfStore 读自身源码并剥掉整行注释（注释里提到某个名字不算接线，这是本仓库的口径）。
func codeBodyOfStore(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("store_windows.go")
	if err != nil {
		t.Fatalf("读自身源码失败: %v", err)
	}
	var code strings.Builder
	for _, line := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		code.WriteString(line)
		code.WriteByte('\n')
	}
	return code.String()
}
