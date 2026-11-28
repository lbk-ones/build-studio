//go:build !windows

package process

import (
	"os/exec"
	"sync"
	"syscall"
)

// command 为非 Windows 平台创建外部命令，路径和参数分别传入，不经 shell 拼接。
func command(path string, args []string) (*exec.Cmd, error) {
	return exec.Command(path, args...), nil
}

// startTree 在独立进程组中启动命令，并返回可重复调用的清理函数，清理时向整个进程组发送终止信号。
func startTree(cmd *exec.Cmd) (func(), error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return sync.OnceFunc(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}), nil
}
