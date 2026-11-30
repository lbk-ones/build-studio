//go:build !windows

package main

import (
	"context"
	"fmt"
)

func runService(func(context.Context) error) error {
	return fmt.Errorf("use systemd or launchd on this platform")
}
