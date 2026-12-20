package dbworker

import (
	"slices"
	"testing"
)

func TestJDBCLocale(t *testing.T) {
	for _, tc := range []struct {
		all, ctype, lang string
		override         bool
	}{
		{"", "", "", true},
		{"C", "en_US.UTF-8", "zh_CN.UTF-8", true},
		{"", "POSIX", "zh_CN.UTF-8", true},
		{"", "", "zh_CN.UTF-8", false},
		{"", "C.utf8", "C", false},
		{"en_US.UTF-8", "C", "C", false},
	} {
		t.Setenv("LC_ALL", tc.all)
		t.Setenv("LC_CTYPE", tc.ctype)
		t.Setenv("LANG", tc.lang)
		if got := slices.Contains(JDBCEnvironment(), "LC_ALL=C.UTF-8"); got != tc.override {
			t.Errorf("locale %+v: override = %t", tc, got)
		}
	}
}
