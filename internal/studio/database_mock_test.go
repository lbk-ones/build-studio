package studio

import (
	"errors"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

func TestDatabaseMockRequiresConfirmation(t *testing.T) {
	req := DatabaseMock{
		SessionID: p.ID(), Table: p.DBObject{Name: "T", Type: "BASE TABLE"},
		Mode: "batch", Rows: 2_000_000, Columns: []DatabaseMockColumn{{"ID", "sequence", ""}},
	}
	// Rejection must happen before acquiring a session or executing any SQL.
	progress, err := (&Studio{}).DatabaseMock(t.Context(), req, nil)
	if err == nil || !strings.Contains(progress.Message, "确认") || progress.Status != "failed" ||
		progress.Rows != 0 || progress.Outcome != "none" || progress.SessionID != req.SessionID {
		t.Fatal(progress, err)
	}
	if insert, err := req.insert(); err != nil || insert.BatchSize != 500 || !reflect.DeepEqual(insert.Mapping, []string{"ID"}) {
		t.Fatal(insert, err)
	}
	for _, invalid := range []func(*DatabaseMock){
		func(m *DatabaseMock) { m.Rows = 0 },
		func(m *DatabaseMock) { m.Rows = 10_000_001 },
		func(m *DatabaseMock) { m.BatchSize = 501 },
		func(m *DatabaseMock) { m.BatchSize = -1 },
		func(m *DatabaseMock) { m.Seed = -1 },
		func(m *DatabaseMock) { m.Table.Type = "VIEW" },
		func(m *DatabaseMock) { m.Table.Name = "" },
		func(m *DatabaseMock) { m.Columns = nil },
		func(m *DatabaseMock) { m.Columns = []DatabaseMockColumn{{"", "sequence", ""}} },
		func(m *DatabaseMock) { m.Columns = []DatabaseMockColumn{{"ID", "text", strings.Repeat("a", 4097)}} },
	} {
		bad := req
		invalid(&bad)
		if _, err := bad.insert(); err == nil {
			t.Fatal("accepted invalid request", bad)
		}
	}
}

func TestDatabaseMockSource(t *testing.T) {
	prec := 3
	columns := []p.DBColumn{
		{Name: "ID", JDBCType: -5}, {Name: "PRICE", JDBCType: 3, Scale: &prec},
		{Name: "TEXT", JDBCType: 12, Size: 8}, {Name: "COUNT", JDBCType: 4},
		{Name: "OPTIONAL", Nullable: true}, {Name: "EMPTY"}, {Name: "UID"},
		{Name: "ZONE", JDBCType: 2014}, {Name: "DEFAULTED", Default: "3"},
		{Name: "GENERATED", Generated: true}, {Name: "AUTOMATIC", AutoIncrement: true},
	}
	req := DatabaseMock{Rows: 7, Seed: 1234, Columns: []DatabaseMockColumn{
		{"ID", "sequence", "9007199254740993"}, {"PRICE", "decimal", "-1,0"},
		{"TEXT", "text", "模拟"}, {"COUNT", "integer", "5,5"}, {"OPTIONAL", "null", ""},
		{"EMPTY", "constant", ""}, {"UID", "uuid", ""}, {"ZONE", "datetime", ""},
	}}
	newSource := func() *mockSource {
		source, err := newMockSource("h2", req, columns)
		if err != nil {
			t.Fatal(err)
		}
		return source
	}
	first, second := newSource(), newSource()
	req.Seed++
	third := newSource()
	uid := regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$")
	price := regexp.MustCompile("^(0[.]000|-1[.]000|-0[.][0-9]{3})$")
	for n := range req.Rows {
		a, err := first.read()
		b, _ := second.read()
		c, _ := third.read()
		if err != nil || !reflect.DeepEqual(a, b) || *a[6] == *c[6] ||
			*a[0] != strconv.FormatInt(9007199254740993+int64(n), 10) || !price.MatchString(*a[1]) ||
			*a[2] != "模拟"+strconv.Itoa(n+1) || *a[3] != "5" || a[4] != nil || *a[5] != "" ||
			!uid.MatchString(*a[6]) || !strings.HasSuffix(*a[7], "+00:00") {
			t.Fatal("invalid generated row", n, err)
		}
	}
	if _, err := first.read(); !errors.Is(err, io.EOF) {
		t.Fatal("source exceeded the requested count", err)
	}
}

func TestDatabaseMockInvalidRules(t *testing.T) {
	columns := []p.DBColumn{
		{Name: "ID", JDBCType: 4}, {Name: "LABEL", JDBCType: 12, Size: 8, Nullable: true},
		{Name: "AUTO", AutoIncrement: true}, {Name: "FORMULA", Generated: true},
	}
	id := DatabaseMockColumn{"ID", "sequence", ""}
	for _, rules := range [][]DatabaseMockColumn{
		{id, id}, {{"LABEL", "null", ""}}, {{"ID", "null", ""}}, {{"ID", "sql", "DELETE FROM X"}},
		{id, {"AUTO", "sequence", ""}}, {id, {"FORMULA", "constant", "a"}}, {id, {"OTHER", "integer", ""}},
		{{"ID", "sequence", "9223372036854775807"}}, {{"ID", "sequence", "2147483646"}},
		{{"ID", "integer", "10,-2"}}, {{"ID", "integer", "0,x"}}, {{"ID", "integer", "0,4,5"}},
		{id, {"LABEL", "text", "前缀"}}, {id, {"LABEL", "constant", "123456789"}},
		{id, {"LABEL", "decimal", "-9223372036854775808,9223372036854775807"}},
	} {
		if _, err := newMockSource("postgresql", DatabaseMock{Rows: 1_000_000, Columns: rules}, columns); err == nil {
			t.Fatalf("accepted invalid rules %+v", rules)
		}
	}
}

func TestDatabaseMockNumericRanges(t *testing.T) {
	scale := 2
	price := p.DBColumn{JDBCType: 3, Size: 4, Scale: &scale}
	tiny := p.DBColumn{JDBCType: -6, Type: "TINYINT"}
	for _, tc := range []struct {
		engine    string
		col       p.DBColumn
		low, high int64
		valid     bool
	}{
		{"mysql", price, -99, 99, true},
		{"mysql", price, 0, 100, false},
		{"mysql", tiny, -128, 127, true},
		{"mysql", tiny, 0, 255, false},
		{"sqlserver", tiny, 0, 255, true},
		{"sqlserver", tiny, -1, 1, false},
	} {
		if err := mockNumberBounds(tc.engine, tc.col, tc.low, tc.high); (err == nil) != tc.valid {
			t.Errorf("unexpected bounds %+v: %v", tc, err)
		}
	}
}
