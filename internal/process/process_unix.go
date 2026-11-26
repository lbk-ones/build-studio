//go:build !windows

package process

import (
	"os/exec"
	"sync"
	"syscall"
)

func command(path string, args []string) (*exec.Cmd, error) {
	return exec.Command(path, args...), nil
}

func startTree(cmd *exec.Cmd) (func(), error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return sync.OnceFunc(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}), nil
}
