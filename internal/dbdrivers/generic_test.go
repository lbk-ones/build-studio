package dbdrivers

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenericDriverManifest(t *testing.T) {
	root := t.TempDir()
	m, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, driver := range m.List() {
		if driver.Engine == "generic" {
			t.Fatal("abstract template exposed as a driver")
		}
	}
	if _, err := m.Resolve(t.Context(), "generic"); err == nil {
		t.Fatal("resolved a template without a local driver")
	}
	jar := filepath.Join(m.root, "vendor.jar")
	if err := os.WriteFile(jar, []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	const prefix = "jdbc:demo://"
	spec := fmt.Sprintf(`{"extends":"generic","urlPrefix":"%s","version":"demo.1","class":"test.demo.Driver","port":5432,"jars":[{"file":"vendor.jar","sha256":"%s"}]}`, prefix, pin("vendor", "local").SHA256)
	write := func(item string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(m.root, "local.json"), []byte("["+item+"]"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(spec)
	m, err = New(root)
	if err != nil {
		t.Fatal(err)
	}
	list := m.List()
	d := list[len(list)-1]
	if d.Engine != "generic" || d.ID != "generic@demo.1" || d.Kind != "custom" || d.Port != 5432 || d.URLPrefix != prefix || d.Class != "test.demo.Driver" || d.RequiredJava != 17 || !d.Installed || len(d.OptionNames) != 0 {
		t.Fatalf("wrong custom driver: %+v", d)
	}
	target, err := m.Resolve(t.Context(), d.ID)
	if err != nil || len(target.Jars) != 1 || target.Jars[0] != jar {
		t.Fatalf("local classpath: %+v %v", target, err)
	}
	url, options, err := JDBCConnection(target.Driver, "::1", 5433, "测试库", false, nil)
	if err != nil || len(options) != 0 || url != "jdbc:demo://[::1]:5433/测试库" {
		t.Fatalf("resolved endpoint %q: %v", url, err)
	}
	if err := os.WriteFile(jar, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Resolve(t.Context(), d.ID); err == nil {
		t.Fatal("accepted modified JAR")
	}

	for _, tc := range [][2]string{
		{`"urlPrefix":"jdbc:demo://",`, ""}, {`"port":5432,`, ""}, {`"class":"test.demo.Driver",`, ""}, {`"version":"demo.1",`, ""},
		{"5432", "0"}, {"5432", "65536"}, {"test.demo.Driver", "invalid class"}, {"demo.1", "../demo"}, {"vendor.jar", "../vendor.jar"},
		{"jdbc:demo://", "jdbc:h2://"}, {"jdbc:demo://", "jdbc:mysql://"}, {"jdbc:demo://", "jdbc:demo://host/"},
		{`"extends":"generic"`, `"extends":"mysql@8.4.0"`},
		{`"jars":`, `"properties":{"ssl":false},"jars":`},
	} {
		write(strings.Replace(spec, tc[0], tc[1], 1))
		if _, err := New(root); err == nil {
			t.Errorf("accepted manifest replacing %q with %q", tc[0], tc[1])
		}
	}
	write(spec + "," + spec)
	if _, err := New(root); err == nil {
		t.Fatal("duplicate generic version accepted")
	}
}

func TestGenericDriverEndpoint(t *testing.T) {
	driver := Driver{Engine: "generic", URLPrefix: "jdbc:vendor-v2://"}
	for _, db := range []string{"", "sales_2026", "app-1.2$"} {
		got, err := genericURL(driver, "db.internal", 1433, db, false)
		if err != nil || got != "jdbc:vendor-v2://db.internal:1433/"+db {
			t.Errorf("invalid endpoint %q %v", got, err)
		}
	}
	if _, err := JDBCURL(driver, "db", 222, "db", true); err == nil {
		t.Fatal("silently accepted TLS")
	}
	if _, _, err := JDBCConnection(driver, "db", 222, "db", false, map[string]string{"connectTimeout": "12"}); err == nil {
		t.Fatal("unsupported connection option accepted")
	}
	for _, port := range []int{-1, 0, 65536} {
		if _, err := JDBCURL(driver, "db", port, "db", false); err == nil {
			t.Errorf("accepted port %d", port)
		}
	}
	for _, host := range []string{"a,b", "host;ssl=true", "localhost:3000", "127.0.0.1/path", "user@host", "[::1]:443", "foo\r\n"} {
		if _, err := genericURL(driver, host, 222, "db", false); err == nil {
			t.Errorf("accepted host %q", host)
		}
	}
	for _, name := range []string{"..", ".", "db\x00", "db?user=other", "db;ssl=true", "other/db", "%2f", "db#secret", strings.Repeat("x", 513)} {
		if _, err := genericURL(driver, "db", 222, name, false); err == nil {
			t.Errorf("accepted database %q", name)
		}
	}
	for _, bad := range []string{"", "jdbc:", "http://", "jdbc:jdbc:demo://", "jdbc:demo:thin://", "jdbc:demo://foo?x=y",
		"jdbc:Demo://\u0000", "jdbc:demo://\n", "jdbc:a b://", "jdbc:foo;other://", "jdbc:demo@host://", "jdbc:foo%2Fbar://",
		"jdbc:file://", "jdbc:mem://", "jdbc:duckdb://", "jdbc:sqlite://", "jdbc:h2://", "jdbc:Oracle://", "jdbc:IRIS://", "jdbc:MySQL://",
		"jdbc:arrow-flight-sql://", "jdbc:flight://", "jdbc:tidb://", "jdbc:" + strings.Repeat("a", 65) + "://"} {
		driver.URLPrefix = bad
		if _, err := genericURL(driver, "db", 222, "db", false); err == nil {
			t.Errorf("accepted prefix %q", bad)
		}
	}
}
