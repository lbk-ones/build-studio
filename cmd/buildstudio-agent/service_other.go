//go:build !windows

package main

import (
	"context"
	"fmt"
)

// runService 提示非 Windows 平台上的调用者使用系统服务管理器。
// 参数是由共享入口传入的 Agent 启动回调。在此分支不会调用它。
func runService(_ func(context.Context) error) error {
	return fmt.Errorf("use systemd or launchd on this platform")
}
