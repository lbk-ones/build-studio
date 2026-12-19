package agentruntime

import (
	"context"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"
)

func newTestTerminal(t *testing.T) (nativeTerminal, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	term, err := startNativeTerminal(ctx, t.TempDir(), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })
	return term, cancel
}

func TestNativeTerminalExit(t *testing.T) {
	term, _ := newTestTerminal(t)
	if err := term.Resize(100, 29); err != nil {
		t.Fatal(err)
	}
	if err := term.Resize(0, 1); err == nil {
		t.Fatal("invalid width accepted")
	}
	command, expected := "stty size\rexit 0\r", "29 100"
	if runtime.GOOS == "windows" {
		command, expected = "set BUILDSTUDIO_PTY_CHECK=PTY\recho %BUILDSTUDIO_PTY_CHECK%-OK\rexit 0\r", "PTY-OK"
	}
	done := make(chan error, 1)
	go func() { done <- term.Wait() }()
	if _, err := io.WriteString(term, command); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(io.LimitReader(term, 1<<20))
	if err != nil || !strings.Contains(string(out), expected) {
		t.Fatalf("unexpected terminal output %q, %v", out, err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Wait blocked after EOF")
	}
}

func TestNativeTerminalDisconnect(t *testing.T) {
	for _, drain := range []bool{false, true} {
		term, cancel := newTestTerminal(t)
		command := "yes terminal-output\r"
		if runtime.GOOS == "windows" {
			command = "for /L %i in (1,1,500000) do @echo terminal-output\r"
		}
		if _, err := io.WriteString(term, command); err != nil {
			t.Fatal(err)
		}
		transfer := make(chan struct{})
		go func() {
			defer close(transfer)
			if drain {
				_, _ = io.Copy(io.Discard, term)
			} else {
				// Fill both pipes, as with a large paste just before disconnect.
				_, _ = io.WriteString(term, strings.Repeat(" ", 1<<20))
			}
		}()
		time.Sleep(150 * time.Millisecond)
		done := make(chan struct{})
		go func() {
			_ = term.Wait()
			<-transfer
			close(done)
		}()
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("cancel failed to stop terminal (reader active=%v)", drain)
		}
		if err := term.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
