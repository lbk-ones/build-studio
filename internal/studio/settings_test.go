package studio

import "testing"

func TestQuitOnClosePersists(t *testing.T) {
	root := t.TempDir()
	for _, test := range []struct {
		want bool
		next bool
	}{
		{want: false, next: true},
		{want: true, next: false},
		{want: false, next: false},
	} {
		func() {
			s, err := Open(root, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if got := s.QuitOnClose(); got != test.want {
				t.Fatalf("quit on close = %t, want %t", got, test.want)
			}
			if err := s.SetQuitOnClose(t.Context(), test.next); err != nil {
				t.Fatal(err)
			}
			if got := s.QuitOnClose(); got != test.next {
				t.Fatalf("quit on close after save = %t, want %t", got, test.next)
			}
		}()
	}
}
