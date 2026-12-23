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
			if d.Port == 0 || NativeEngine(d.Engine) {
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
		{"trino", "tpch/tiny", "jdbc:trino://[::1]:25000/tpch/tiny?SSL=true", true},
		{"trino", "", "jdbc:trino://[::1]:25000?SSL=false", false},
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

func TestPostgreSQLURL(t *testing.T) {
	d := Driver{Engine: "postgresql", URLPrefix: "jdbc:postgresql://"}
	for _, tc := range []struct {
		host, db, expected string
		ssl                bool
	}{
		{"db.example", "", "jdbc:postgresql://db.example:5432/?sslmode=disable", false},
		{"db.example", "sales", "jdbc:postgresql://db.example:5432/sales?sslmode=verify-full", true},
		{"::1", "测试", "jdbc:postgresql://[::1]:5432/测试?sslmode=verify-full", true},
	} {
		got, err := JDBCURL(d, tc.host, 5432, tc.db, tc.ssl)
		if err != nil || got != tc.expected {
			t.Errorf("got %q, %v; want %q", got, err, tc.expected)
		}
	}
	for _, name := range []string{"test?sslmode=disable", "test%3Fsslmode=disable", "db&sslrootcert=other"} {
		if _, err := JDBCURL(d, "localhost", 5432, name, true); err == nil {
			t.Errorf("accepted pgJDBC option in database name %q", name)
		}
	}
	d.URLPrefix = "jdbc:opengauss://"
	if _, err := JDBCURL(d, "localhost", 5432, "app", true); err == nil {
		t.Fatal("accepted openGauss protocol with pgJDBC")
	}
}

func TestDorisProtocols(t *testing.T) {
	for _, tc := range []struct {
		prefix, plain, secure string
		port                  int
	}{
		{"jdbc:mysql://", ":9030/sales?sslMode=DISABLED&", ":9030/sales?sslMode=VERIFY_IDENTITY&", 9030},
		{"jdbc:arrow-flight-sql://", ":8070?useEncryption=false&", ":8070?useEncryption=true&", 8070},
	} {
		d := Driver{Engine: "doris", URLPrefix: tc.prefix}
		for _, ssl := range []bool{false, true} {
			want := tc.plain
			if ssl {
				want = tc.secure
			}
			if tc.port == 9030 {
				want += "allowLoadLocalInfile=false&allowUrlInLocalInfile=false"
			} else {
				want += "disableCertificateVerification=false"
			}
			got, err := JDBCURL(d, "fe.example", tc.port, "sales", ssl)
			if err != nil || got != tc.prefix+"fe.example"+want {
				t.Errorf("unexpected Doris URL for %s, TLS %t: %s %v", tc.prefix, ssl, got, err)
			}
		}
	}
}

func TestHiveAndIRIS(t *testing.T) {
	for _, tc := range []struct {
		engine, class, database, plain, secure string
		port                                   int
	}{
		{"hive", "org.apache.hive.jdbc.HiveDriver", "sales_q1", "jdbc:hive2://db:10000/default;ssl=false", "jdbc:hive2://db:10000/sales_q1;ssl=true", 10000},
		{"iris", "com.intersystems.jdbc.IRISDriver", "%SYS", "jdbc:IRIS://db:1972/USER", "jdbc:IRIS://db:1972/%SYS/:::true", 1972},
	} {
		for _, d := range builtin {
			if d.Engine != tc.engine {
				continue
			}
			if d.Kind != "native" || d.Class != tc.class || d.Port != tc.port || len(d.files) != 1 {
				t.Fatalf("invalid native JDBC profile: %+v", d.Driver)
			}
			if d.Engine == "hive" && !strings.HasSuffix(d.files[0].path(), "-standalone.jar") {
				t.Fatalf("Hive requires a standalone JAR: %s", d.files[0].path())
			}
			plain, err := JDBCURL(d.Driver, "db", d.Port, "", false)
			if err != nil || plain != tc.plain {
				t.Fatalf("%s default connection: %q, %v", d.ID, plain, err)
			}
			secure, err := JDBCURL(d.Driver, "db", d.Port, tc.database, true)
			if err != nil || secure != tc.secure {
				t.Fatalf("%s TLS connection: %q, %v", d.ID, secure, err)
			}
			for _, name := range []string{"db;ssl=false", "db;initFile=test", "db/:::false", "USER/debug.log", "%SYS%2f", "%2f", "db?auth=none"} {
				if _, err := JDBCURL(d.Driver, "db", d.Port, name, true); err == nil {
					t.Errorf("%s accepted JDBC options in %q", d.ID, name)
				}
			}
		}
	}
}

func TestLocalFileURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "数据 1")
	for _, engine := range []string{"sqlite", "h2", "duckdb"} {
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
		} else if got != "jdbc:"+engine+":"+path {
			t.Errorf("%s: %s", engine, got)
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
