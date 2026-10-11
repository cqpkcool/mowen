//go:build windows

package main

import (
	"github.com/mowen/mowen-go/src/internal/wechat"
)

func newCompanion() wechat.Client {
	return wechat.NewWindowsCompanion(wechat.Config{Mode: "windows", AutoSend: true})
}
