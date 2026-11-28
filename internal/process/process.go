package process

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"
)

// Run 执行外部程序，将标准输出和标准错误分别交给指定的写入目标。
// 此入口不提供标准输入，进程启动、取消和清理由 RunWithInput 统一处理。
func Run(ctx context.Context, path, dir string, args, env []string, stdout, stderr io.Writer) error {
	return RunWithInput(ctx, path, dir, args, env, nil, stdout, stderr)
}

// RunWithInput 在指定目录启动程序，继承系统环境并叠加调用方提供的环境变量。
// 正常结束时返回进程等待结果。上下文取消或超时时停止进程树，等待子进程退出并回收后返回上下文错误。
func RunWithInput(ctx context.Context, path, dir string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd, err := command(path, args)
	if err != nil {
		return err
	}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	// 进程退出后，限制等待仍未关闭的输入输出管道的时间。
	cmd.WaitDelay = 2 * time.Second
	stop, err := startTree(cmd)
	if err != nil {
		return fmt.Errorf("启动 %s: %w", path, err)
	}
	// 正常退出时也清理同一进程树中可能仍存活的后代。停止函数由平台实现保证可以重复调用。
	defer stop()
	result := make(chan error, 1)
	go func() { result <- cmd.Wait() }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		stop()
		<-result
		return ctx.Err()
	}
}
