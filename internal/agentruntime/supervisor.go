package agentruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"

	"build-studio/internal/process"
	p "build-studio/pkg/agentprotocol"
)

const SupervisorArgument = "--process-supervisor"

type supervisedCommand struct {
	Path        string
	Dir         string
	Args        []string
	Environment []string
	Input       []byte
}

// The supervisor owns the process group on Unix. EOF on its control pipe stops
// the build even if the Agent exits without running its normal shutdown path.
func (r *Runtime) runCommand(ctx context.Context, path, dir string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if !r.config.SuperviseProcesses || runtime.GOOS == "windows" {
		return process.RunWithInput(ctx, path, dir, args, env, stdin, stdout, stderr)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	input := supervisedCommand{Path: path, Dir: dir, Args: args, Environment: env}
	if stdin != nil {
		var err error
		input.Input, err = io.ReadAll(io.LimitReader(stdin, p.FrameLimit+1))
		if err != nil || len(input.Input) > p.FrameLimit {
			return fmt.Errorf("invalid process input")
		}
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return err
	}
	defer read.Close()
	defer write.Close()
	cmd := exec.Command(self, SupervisorArgument)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = read, stdout, stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = read.Close()
	stop := context.AfterFunc(ctx, func() { _ = write.Close() })
	defer stop()
	encodeErr := json.NewEncoder(write).Encode(input)
	if encodeErr != nil {
		_ = write.Close()
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.Join(encodeErr, err)
}

func SuperviseProcess() int {
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadBytes('\n')
	var command supervisedCommand
	if err != nil || len(line) > 2*p.FrameLimit || json.Unmarshal(line, &command) != nil || command.Path == "" {
		return 125
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, reader)
		cancel()
	}()
	var input io.Reader
	if command.Input != nil {
		input = bytes.NewReader(command.Input)
	}
	err = process.RunWithInput(ctx, command.Path, command.Dir, command.Args, command.Environment, input, os.Stdout, os.Stderr)
	if err == nil {
		return 0
	}
	var failure *exec.ExitError
	if errors.As(err, &failure) && failure.ExitCode() >= 0 {
		return failure.ExitCode()
	}
	if ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return 125
}
