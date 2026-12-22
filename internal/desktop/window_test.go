package desktop

import "testing"

func TestExplicitQuit(t *testing.T) {
	for _, tray := range []bool{true, false} {
		calls := 0
		service := New(nil, nil, nil, tray, func() { calls++ })
		if err := service.Quit("cancel"); err == nil || calls != 0 {
			t.Fatal("unknown action should not quit")
		}
		if err := service.Quit("quit"); err != nil || calls != 1 {
			t.Fatalf("explicit quit with tray=%t: calls=%d err=%v", tray, calls, err)
		}
	}
}
