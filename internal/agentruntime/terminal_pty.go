package agentruntime

import (
	"context"
	"fmt"
	"io"
	"sync"
)

// A single reader and writer can run independently of Resize, Wait and Close.
// Drain Read before Close on a normal exit so the final output is delivered.
type nativeTerminal interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
	Wait() error
}

type nativePTY struct {
	io.Reader
	io.Writer
	resize func(cols, rows int) error
	close  func() error
	wait   func() error
}

func terminalSizeOK(cols, rows int) bool {
	return cols > 0 && rows > 0 && cols <= 32767 && rows <= 32767
}

func startNativeTerminal(ctx context.Context, dir string, cols, rows int) (nativeTerminal, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !terminalSizeOK(cols, rows) {
		return nil, fmt.Errorf("invalid terminal size %dx%d", cols, rows)
	}
	t, err := openNativePTY(dir, cols, rows)
	if err != nil {
		return nil, err
	}
	t.close = sync.OnceValue(t.close)
	t.wait = sync.OnceValue(t.wait)
	stop := context.AfterFunc(ctx, func() { _ = t.Close() })
	// Reap even when the caller is blocked in Read or the connection has gone.
	go func() {
		_ = t.Wait()
		stop()
	}()
	return t, nil
}

func (t *nativePTY) Resize(cols, rows int) error {
	if !terminalSizeOK(cols, rows) {
		return fmt.Errorf("invalid terminal size %dx%d", cols, rows)
	}
	return t.resize(cols, rows)
}

func (t *nativePTY) Wait() error  { return t.wait() }
func (t *nativePTY) Close() error { return t.close() }
