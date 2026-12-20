package desktop

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestDatabaseScriptEncodingAndSize(t *testing.T) {
	for _, sql := range []string{"SELECT 1;\r\n-- 测试", "", strings.Repeat("x", maxEditorScript-3)} {
		value, err := readDatabaseScript(strings.NewReader("\ufeff" + sql))
		if err != nil || value != sql {
			t.Fatalf("valid UTF-8 script of length %d: %v", len(sql), err)
		}
	}
	for _, sql := range []string{"a\x00b", "a\xffb", strings.Repeat("x", maxEditorScript+1)} {
		if _, err := readDatabaseScript(strings.NewReader(sql)); err == nil {
			t.Fatal("invalid script accepted")
		}
	}
	if _, err := readDatabaseScript(iotest.ErrReader(io.ErrUnexpectedEOF)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
}
