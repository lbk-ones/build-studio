package dbdrivers

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestURLProtocolAndTLS(t *testing.T) {
	unavailable := map[string]bool{"dm": true, "shenzhou": true, "gbase": true}
	for _, d := range Builtins() {
		t.Run(d.ID, func(t *testing.T) {
			if d.Port == 0 {
				return
			}
			url, err := JDBCURL(d, "db.example", d.Port, "app", false)
			if err != nil || !strings.HasPrefix(url, d.URLPrefix+"db.example:") {
				t.Fatalf("%s %v", url, err)
			}
			secure, err := JDBCURL(d, "db.example", d.Port, "app", true)
			if unavailable[d.Engine] {
				if err == nil || secure != "" {
					t.Errorf("silently downgraded TLS: %s", secure)
				}
			} else if err != nil || secure == url || !strings.Contains(secure, "db.example:") {
				t.Errorf("bad TLS URL: %s %v", secure, err)
			}
			for _, host := range []string{"localhost", "a-b.example.net", "127.0.0.1", "[::1]", "::1", "db_internal"} {
				if _, err := JDBCURL(d, host, d.Port, "app", false); err != nil {
					t.Error(host, err)
				}
			}
			for _, host := range []string{"", "usr:pass@host", "a.com/db", "jdbc:mysql://remote", "bad;property=value", "localhost:1234", "a[1]", "one,two", "..", "::1%en0", "localhost\n", "127.0.0.1%2f", "a=b", "a?b", "a\\b"} {
				if _, err := JDBCURL(d, host, d.Port, "app", false); err == nil {
					t.Errorf("accepted host %q", host)
				}
			}
			for _, port := range []int{-1, 0, 65536} {
				if _, err := JDBCURL(d, "host", port, "app", false); err == nil {
					t.Errorf("accepted port %d", port)
				}
			}
			for _, db := range []string{"db?serverTimezone=UTC", "a;encrypt=false", "../aaa", "..", "db:options", "db%3b", "db&property", "db#fragment", "db\nname", "db\\file", "jdbc:sqlite:memory", "db@other", "db=other", "name\x00", "db'", "db\u0060"} {
				if _, err := JDBCURL(d, "host", d.Port, db, false); err == nil {
					t.Errorf("accepted name %q", db)
				}
			}
		})
	}
}

func TestURLSpecialCases(t *testing.T) {
	for _, tc := range []struct {
		engine, db, part string
		ssl              bool
	}{
		{"starrocks", "app", "/default_catalog.app?", false},
		{"starrocks", "other.app", "/other.app?", false},
		{"mysql", "app", "sslMode=VERIFY_IDENTITY", true},
		{"opengauss", "app", "jdbc:opengauss://[::1]:25000/app?sslmode=verify-full", true},
		{"gaussdb", "app", "jdbc:gaussdb://[::1]", true},
		{"dm", "APP", "?schema=APP", false},
		{"gbase", "app", "jdbc:gbasedbt-sqli://[::1]:25000/app:DELIMIDENT=Y", false},
		{"db2", "APP", "sslConnection=true;sslClientHostnameValidation=BASIC;", true},
		{"oracle", "freepdb1", "@tcps://[::1]:25000/freepdb1?ssl_server_dn_match=true", true},
		{"sqlserver", "app", ";databaseName=app;encrypt=true;trustServerCertificate=false", true},
		{"clickhouse", "app", "clickhouse:https://[::1]:25000/app?ssl=true&sslmode=strict", true},
	} {
		got, err := JDBCURL(Driver{Engine: tc.engine}, "::1", 25000, tc.db, tc.ssl)
		if err != nil || !strings.Contains(got, tc.part) {
			t.Errorf("%s: %q %v", tc.engine, got, err)
		}
	}
	if _, err := JDBCURL(Driver{Engine: "mysql", URLPrefix: "jdbc:h2:mem:"}, "host", 1234, "db", false); err == nil {
		t.Fatal("arbitrary protocol")
	}
}

func TestLocalFileURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "数据 1")
	for _, engine := range []string{"sqlite", "h2"} {
		d := Driver{Engine: engine}
		got, err := JDBCURL(d, "", 0, path, false)
		if err != nil {
			t.Fatal(err)
		}
		if engine == "h2" {
			withExt, err := JDBCURL(d, "", 0, path+".mv.db.MV.DB", false)
			if err != nil || got != "jdbc:h2:file:"+filepath.ToSlash(path) || withExt != got {
				t.Errorf("H2: %s vs %s", got, withExt)
			}
		} else if got != "jdbc:sqlite:"+path {
			t.Errorf("SQLite: %s", got)
		}
		if _, err := JDBCURL(d, "", 0, ":memory:", false); err != nil {
			t.Fatal(err)
		}
		if _, err := JDBCURL(d, "", 0, path, true); err == nil {
			t.Fatalf("%s unexpectedly accepted TLS", engine)
		}
		for _, bad := range []string{"", "relative", "..", "./db", "mem:db", "file://host/x", "jdbc:sqlite::memory:", ":memory:;INIT=RUNSCRIPT", "tcp://remote/db", path + ";INIT=RUNSCRIPT", path + "?mode=rw", path + "%3bINIT", path + "\n", path + ":stream", path + "/../other", `\\server\share\test`} {
			if _, err := JDBCURL(d, "", 0, bad, false); err == nil {
				t.Errorf("%s accepted %q", engine, bad)
			}
		}
	}
}
