package dbdrivers

import (
	"slices"
	"strings"
	"testing"
)

func TestJDBCOptions(t *testing.T) {
	for _, tc := range []struct {
		engine, name, value string
	}{
		{"sqlserver", "applicationName", "Build Studio"}, {"sqlserver", "loginTimeout", "30"},
		{"postgresql", "ApplicationName", "开发环境"}, {"postgresql", "currentSchema", "demo,public"},
		{"mysql", "serverTimezone", "Asia/Shanghai"}, {"mysql", "useUnicode", "true"},
		{"mariadb", "connectTimeout", "8000"}, {"mariadb", "connectionTimeZone", "+08:00"},
		{"sqlite", "foreign_keys", "true"}, {"h2", "MODE", "PostgreSQL"},
		{"oracle", "oracle.net.CONNECT_TIMEOUT", "5000"}, {"db2", "currentSchema", "TEST"},
		{"gbase", "DB_LOCALE", "zh_cn.utf8"}, {"hive", "fetchSize", "50"},
	} {
		d := Driver{Engine: tc.engine}
		if !slices.Contains(optionNames(d), tc.name) {
			t.Errorf("option %s for %s not advertised", tc.name, tc.engine)
		}
		if err := ValidateOptions(d, map[string]string{tc.name: tc.value}); err != nil {
			t.Fatal(tc.engine, err)
		}
	}
	for _, tc := range []struct{ engine, name, value string }{
		{"postgresql", "ApplicationName", "bad;sslmode=disable"},
		{"sqlserver", "applicationName", "a\nb"}, {"sqlserver", "selectMethod", "all"},
		{"postgresql", "currentSchema", "123;other"}, {"oracle", "defaultRowPrefetch", "1000000"},
		{"mariadb", "socketTimeout", "-1"}, {"h2", "MODE", "REGULAR;INIT=SET MODE MySQL"},
		{"mysql", "connectTimeout", "4294967296"}, {"mysql", "serverTimezone", "../secret"},
		{"mysql", "applicationName", "Build Studio"}, {"postgresql", "applicationName", "build studio"},
		{"sqlserver", "sendStringParametersAsUnicode", "not-a-boolean"},
		{"mysql", "serverTimezone", strings.Repeat("x", 513)},
		{"gbase", "CLIENT_LOCALE", "zh_cn.utf8;other=yes"}, {"hive", "fetchSize", "1;ssl=false"},
		{"hive", "fetchSize", "0"}, {"hive", "fetchSize", "1001"}, {"doris", "threadPoolSize", "17"},
	} {
		if err := ValidateOptions(Driver{Engine: tc.engine}, map[string]string{tc.name: tc.value}); err == nil {
			t.Errorf("accepted invalid %s %s", tc.engine, tc.name)
		}
	}
	for _, d := range Builtins() {
		for _, name := range []string{"password", "user", "serverName", "host", "portNumber", "jdbcUrl", "socketFactory", "sslmode", "ssl", "encrypt", "trustServerCertificate", "init", "INIT", "open_mode", "accessMode", "allowLoadLocalInfile", "allowPublicKeyRetrieval", "options", "readOnlyMode", "socketFactoryClass"} {
			if err := ValidateOptions(d, map[string]string{name: "true"}); err == nil {
				t.Errorf("%s accepted %s", d.ID, name)
			}
		}
	}
	forged := Driver{Engine: "doris", URLPrefix: "jdbc:arrow-flight-sql://", OptionNames: []string{"connectTimeout"}}
	if err := ValidateOptions(forged, map[string]string{"connectTimeout": "1"}); err == nil {
		t.Fatal("Flight driver accepted a MySQL option")
	}
	if err := ValidateOptions(forged, map[string]string{"threadPoolSize": "4"}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateOptions(Driver{Engine: "doris", URLPrefix: "jdbc:mysql://"}, map[string]string{"threadPoolSize": "2"}); err == nil {
		t.Fatal("Doris FE should not accept Flight options")
	}
}

func TestJDBCConnectionProperties(t *testing.T) {
	hive := Driver{Engine: "hive"}
	options := map[string]string{"fetchSize": "80"}
	url, props, err := JDBCConnection(hive, "db", 10000, "default", true, options)
	if err != nil || url != "jdbc:hive2://db:10000/default;fetchSize=80;ssl=true" || len(props) > 0 || options["fetchSize"] != "80" {
		t.Fatalf("expected Hive session option before TLS: %s %v", url, err)
	}
	url, props, err = JDBCConnection(Driver{Engine: "sqlserver"}, "localhost", 1433, "demo_schema", false, map[string]string{"applicationName": "Build Studio"})
	if err != nil || url != "jdbc:sqlserver://localhost:1433;databaseName=demo_schema;encrypt=false;trustServerCertificate=false" || props["applicationName"] != "Build Studio" {
		t.Fatalf("expected SQL Server driver property: %s %v", url, err)
	}
	if _, _, err = JDBCConnection(hive, "db", 10000, "default", true, map[string]string{"fetchSize": "2;ssl=false"}); err == nil {
		t.Fatal("malformed Hive parameter bypassed validation")
	}
}
