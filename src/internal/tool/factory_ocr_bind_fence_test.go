package tool

// OCR 远程档的装配围栏（2026-10-27）。
//
// 为什么要单独钉这一行：nuphus 的 42 条工具由 defs 表批量构造，构造期拿不到 DAO，
// 所以远程 OCR 那一档靠一条包级注入（nuphus.BindModelConfigs）接上 model_configs。
// 这条线断了没有任何编译期信号：go build 过、nuphus 包测试全绿（它们自己绑了替身），
// 只有真机把档位切成 model 时才表现为「模型配置表不可用，取不到 id=… 那一行」——
// 而那句话看起来像「用户没配好」，实际是装配漏了一行。

import (
	"os"
	"strings"
	"testing"
)

// readFactorySrc 读 factory.go 原文（把 \r\n 归一成 \n，与 web 包那批围栏同口径）。
func readFactorySrc(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("factory.go")
	if err != nil {
		t.Fatalf("读取 factory.go 失败：%v", err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// TestFactoryBindsModelConfigsBeforeNuphusRegister 注入必须排在注册之前，且各恰好一次。
func TestFactoryBindsModelConfigsBeforeNuphusRegister(t *testing.T) {
	src := readFactorySrc(t)
	const bind = "nuphus.BindModelConfigs(modelConfigs)"
	const register = "nuphus.Register(reg)"

	if n := strings.Count(src, bind); n != 1 {
		t.Fatalf("装配里 %s 现有 %d 处（出厂 1 处）：0 处是远程 OCR 永远报「模型配置表不可用」，2 处是两条注入链争同一个包级变量", bind, n)
	}
	iBind := strings.Index(src, bind)
	iReg := strings.Index(src, register)
	if iReg < 0 {
		t.Fatal("装配里找不到 nuphus.Register(reg)：本围栏靠它取「先后」这条判据")
	}
	if iBind > iReg {
		t.Fatal("BindModelConfigs 排到了 Register 之后：注册期构造出的那批工具读到的仍是未绑定的 DAO")
	}
}
