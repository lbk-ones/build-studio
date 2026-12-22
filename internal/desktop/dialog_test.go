package desktop

import (
	"errors"
	"fmt"
	"testing"
)

func TestDialogSelection(t *testing.T) {
	for _, err := range []error{nil, errors.New("cancelled by user"), fmt.Errorf("dialog: %w", errors.New("Canceled by user"))} {
		if path, err := dialogSelection("", err); path != "" || err != nil {
			t.Fatal(path, err)
		}
	}
	if path, err := dialogSelection("file.sql", nil); path != "file.sql" || err != nil {
		t.Fatal(path, err)
	}
	failure := errors.New("access denied")
	if _, err := dialogSelection("", failure); err != failure {
		t.Fatal("lost native error")
	}
}
