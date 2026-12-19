//go:build linux || darwin

package agentruntime

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type ptyReader struct {
	file   *os.File
	exited <-chan struct{}
}

func (p ptyReader) Read(b []byte) (int, error) {
	// Drain any buffered data even if a slow reader was paused when Wait
	// set the deadline. A background job can outlive the shell and hold the slave.
	select {
	case <-p.exited:
		_ = p.file.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	default:
	}
	n, err := p.file.Read(b)
	// Linux reports EIO once the last slave descriptor is closed.
	if errors.Is(err, unix.EIO) || errors.Is(err, os.ErrDeadlineExceeded) {
		err = io.EOF
	}
	return n, err
}

func openNativePTY(dir string, cols, rows int) (_ *nativePTY, err error) {
	// O_NONBLOCK lets os.File.Close interrupt a pending Read or Write.
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = master.Close()
		}
	}()
	name, err := terminalSlaveName(int(master.Fd()))
	if err != nil {
		return nil, err
	}
	slave, err := os.OpenFile(name, os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	defer slave.Close()
	raw, err := master.SyscallConn()
	if err != nil {
		return nil, err
	}
	resize := func(cols, rows int) error {
		var ioctlErr error
		if err := raw.Control(func(fd uintptr) {
			ioctlErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Col: uint16(cols), Row: uint16(rows)})
		}); err != nil {
			return err
		}
		return ioctlErr
	}
	if err := resize(cols, rows); err != nil {
		return nil, err
	}
	shell := defaultInteractiveShell
	if _, err := os.Stat(shell); errors.Is(err, os.ErrNotExist) {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell, "-i")
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "TERM=xterm-256color")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan struct{})
	return &nativePTY{
		Reader: ptyReader{master, exited}, Writer: master, resize: resize,
		wait: func() error {
			err := cmd.Wait()
			close(exited)
			_ = master.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			return err
		},
		close: func() error {
			// A job-control shell gives the foreground job its own process group.
			_ = raw.Control(func(fd uintptr) {
				if pg, err := unix.IoctlGetInt(int(fd), unix.TIOCGPGRP); err == nil && pg > 1 && pg != cmd.Process.Pid {
					_ = unix.Kill(-pg, unix.SIGKILL)
				}
			})
			// Let the shell notify its background jobs before forcing exit.
			_ = cmd.Process.Signal(unix.SIGHUP)
			err := master.Close()
			select {
			case <-exited:
			case <-time.After(250 * time.Millisecond):
				_ = cmd.Process.Kill()
			}
			return err
		},
	}, nil
}
