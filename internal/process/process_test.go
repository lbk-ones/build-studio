package process

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestCancellationStopsDescendants(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- Run(ctx, self, dir, []string{"-test.run=^TestProcessHelper$", "--", "parent"}, nil, io.Discard, io.Discard)
	}()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	poll := time.NewTicker(15 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case err := <-result:
			t.Fatalf("process exited before cancellation: %v", err)
		case <-timer.C:
			t.Fatal("descendant did not start")
		case <-poll.C:
			if _, err := os.Stat(filepath.Join(dir, "ready")); err != nil {
				continue
			}
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("run returned %v, want context cancellation", err)
				}
			case <-timer.C:
				t.Fatal("process did not exit after cancellation")
			}
			time.Sleep(1250 * time.Millisecond)
			if _, err := os.Stat(filepath.Join(dir, "descendant-finished")); !os.IsNotExist(err) {
				t.Fatal("descendant continued after cancellation")
			}
			return
		}
	}
}

func TestProcessHelper(t *testing.T) {
	args := os.Args
	index := slices.Index(args, "--")
	if index < 0 || index+1 >= len(args) {
		return
	}
	switch args[index+1] {
	case "parent":
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		child := exec.Command(self, "-test.run=^TestProcessHelper$", "--", "child")
		if err := child.Run(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(4 * time.Second)
	case "child":
		if err := os.WriteFile("ready", nil, 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		if err := os.WriteFile("descendant-finished", nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
