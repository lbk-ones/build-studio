package studio

import (
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

func TestDatabaseDMImportChecks(t *testing.T) {
	columns := []p.DBColumn{
		{Name: "stamp", JDBCType: 93, Scale: new(3)},
		{Name: "amount", JDBCType: 3, Scale: new(3)},
		{Name: "no_scale", JDBCType: 92},
	}
	checks := databaseImportChecks("dm", columns, []string{"amount", "no_scale", "stamp"})
	if len(checks) != 1 {
		t.Fatal("expected one time precision check")
	}
	row := []*string{new("1.2345"), new("12:30:01.12345"), new("2025-12-31 23:59:59.9999")}
	if err := checks.validate(row, 21); err == nil || !strings.Contains(err.Error(), "第 21 行") || !strings.Contains(err.Error(), "stamp") {
		t.Fatal("missing DM time precision check", err)
	}
}

func TestDatabaseGaussImportChecks(t *testing.T) {
	columns := []p.DBColumn{
		{Name: "clock", Type: "timetz", JDBCType: 92, Scale: new(0)},
		{Name: "stamp", Type: "timestamptz", JDBCType: 93, Scale: new(3)},
		{Name: "d", Type: "datea", JDBCType: 93, Scale: new(0)},
		{Name: "qty", Type: "numeric", JDBCType: 2, Scale: new(3)},
	}
	for _, engine := range []string{"opengauss", "gaussdb"} {
		checks := databaseImportChecks(engine, columns, []string{"d", "clock", "stamp", "qty"})
		if len(checks) != 2 {
			t.Fatal(engine, "expected checks for timetz and timestamptz only")
		}
		row := []*string{new("2024-02-29 12:13:14 AD"), new("12:13:14.000+08"), new("2024-02-29 12:13:14.123000Z"), new("1.2345")}
		if err := checks.validate(row, 1); err != nil {
			t.Fatal(engine, err)
		}
		row[2] = new("2024-02-29 12:13:14.123001+08:00")
		if err := checks.validate(row, 2); err == nil || !strings.Contains(err.Error(), "stamp") {
			t.Fatal(engine, "expected millisecond precision check", err)
		}
		row[1] = new("12:13:14.100+08")
		if err := checks.validate(row, 3); err == nil || !strings.Contains(err.Error(), "clock") {
			t.Fatal(engine, "expected whole-second precision check", err)
		}
	}
}

func TestDatabaseGaussImportBits(t *testing.T) {
	columns := []p.DBColumn{
		{Name: "bits", Type: "bit", Size: 5},
		{Name: "flag", Type: "bool", Size: 1},
		{Name: "varbits", Type: "VARBIT", Size: 6},
		{Name: "unbounded", Type: "bit varying"},
	}
	mapping := []string{"", "varbits", "flag", "bits", "unbounded"}
	for _, engine := range []string{"opengauss", "gaussdb"} {
		checks := databaseImportChecks(engine, columns, mapping)
		skipped, binary, flag, fixed := "x", "000011", "true", "01010"
		row := []*string{&skipped, &binary, &flag, &fixed, &binary}
		if err := checks.validate(row, 1); err != nil {
			t.Fatal(engine, err)
		}
		if err := checks.validate(make([]*string, len(row)), 2); err != nil {
			t.Fatal(engine, "NULL", err)
		}
		for _, bad := range []struct {
			index int
			value string
		}{{1, "0000000"}, {1, "12"}, {3, "0101"}, {3, "000011"}, {3, "false"}, {4, "01 "}} {
			copyRow := append([]*string(nil), row...)
			copyRow[bad.index] = &bad.value
			err := checks.validate(copyRow, 19)
			if err == nil || !strings.Contains(err.Error(), "第 19 行") || !strings.Contains(err.Error(), mapping[bad.index]) {
				t.Fatalf("%s %s width or alphabet validation: %v", engine, mapping[bad.index], err)
			}
		}
	}
	if len(databaseImportChecks("sqlserver", columns, mapping)) != 0 {
		t.Fatal("SQL Server BIT is a boolean")
	}
}
