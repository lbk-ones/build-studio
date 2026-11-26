package process

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"
)

func Run(ctx context.Context, path, dir string, args, env []string, stdout, stderr io.Writer) error {
	return RunWithInput(ctx, path, dir, args, env, nil, stdout, stderr)
}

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
	cmd.WaitDelay = 2 * time.Second
	stop, err := startTree(cmd)
	if err != nil {
		return fmt.Errorf("启动 %s: %w", path, err)
	}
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
