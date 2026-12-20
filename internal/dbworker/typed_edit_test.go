package dbworker

import (
	"encoding/json"
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

// Import uses JDBC metadata verbatim. Row editing binds the row as previously
// returned by the driver, including any driver-specific date/offset spelling.
func testTypedEdit(t *testing.T, s *Session, opened p.DBResponse, engine, table string) {
	t.Helper()
	query := func(sql string) p.DBResponse { t.Helper(); return run(t, s, p.DBRequest{Action: "query", SQL: sql}) }
	types := "amount DECIMAL(36,12), rawbytes VARBINARY(16), payload JSON"
	localTime := "TIMESTAMP(6)"
	timestamp := "TIMESTAMP(6) WITH TIME ZONE"
	if engine == "sqlite" {
		types = "amount DECIMAL(10,2), rawbytes BLOB, payload JSON"
		timestamp = `"TIMESTAMP(6) WITH TIME ZONE"`
	}
	if engine == "opengauss" {
		types = "amount DECIMAL(36,12), rawbytes BYTEA, payload JSONB"
		if opened.Compatibility == "B" {
			// Dolphin maps DATETIME to timestamp, and bare TIMESTAMP to
			// timestamptz. Exercise both vendor spellings with their own values.
			localTime, timestamp = "DATETIME(6)", "TIMESTAMP(6)"
		}
	}
	query("CREATE TABLE " + table + " (id BIGINT PRIMARY KEY, label VARCHAR(64), " + types + ", stamp " + localTime + ", stampz " + timestamp + ", born DATE, enabled BOOLEAN)")
	defer query("DROP TABLE " + table)
	req := p.DBRequest{Action: "describe", Catalog: opened.Catalog, Schema: opened.Schema, Table: table}
	if engine == "h2" {
		req.Table = strings.ToUpper(req.Table)
	}
	desc := run(t, s, req)
	if len(desc.Columns) != 9 || !desc.Columns[0].PrimaryKey {
		t.Fatalf("invalid table description: %+v", desc.Columns)
	}
	var names, params, where []string
	if engine == "sqlite" { // Typeless storage still retains authored declarations.
		if desc.Columns[6].Type != "TIMESTAMP(6) WITH TIME ZONE" {
			t.Fatalf("timezone declaration: %s", desc.Columns[6].Type)
		}
	}
	for _, c := range desc.Columns {
		names = append(names, c.Name)
		params = append(params, c.Type)
		where = append(where, c.Name+"=?")
	}
	t.Log("bound types", params)
	if engine == "opengauss" && (!strings.EqualFold(params[5], "timestamp") || !strings.EqualFold(params[6], "timestamptz")) {
		t.Fatalf("unexpected local/offset timestamp types: %s, %s", params[5], params[6])
	}
	amount := "123456789012345678901234.123456789012"
	if engine == "sqlite" {
		amount = "12345.25"
	}
	row := []*string{val("9007199254740999"), val("原始 '标签'"), val(amount), val("0x00ffaa01"), val("{\"key\":\"中文\"}"), val("2025-02-03 04:05:06.123456"), val("2025-02-03 04:05:06.654321+08:00"), val("2000-02-29"), val("true")}
	batch := p.DBRequest{Action: "batch", SQL: "INSERT INTO " + table + " (" + strings.Join(names, ",") + ") VALUES (?,?,?,?,?,?,?,?,?)", ParamTypes: params, Batch: [][]*string{row}}
	run(t, s, batch)
	if engine == "opengauss" && opened.Compatibility == "B" {
		utc := query("SELECT CASE WHEN stampz = TIMESTAMPTZ '2025-02-02 20:05:06.654321+00:00' THEN 1 ELSE 0 END FROM " + table)
		if len(utc.Rows) != 1 || utc.Rows[0][0] == nil || *utc.Rows[0][0] != "1" {
			t.Error("the bound +08:00 timestamp changed its absolute instant")
		}
		missingOffset := p.DBRequest{Action: "query", SQL: "SELECT ?", Params: []*string{row[5]}, ParamTypes: []string{params[6]}}
		if got, err := s.Call(t.Context(), missingOffset); err == nil || got.SQLState != "22018" {
			t.Fatalf("offset-free TIMESTAMPTZ was not rejected: %v (%s)", err, got.SQLState)
		}
	}
	data := query("SELECT * FROM " + table)
	if len(data.Rows) != 1 {
		t.Fatalf("want 1 row, got %d", len(data.Rows))
	}
	result := data.Rows[0]
	for i, v := range result {
		if v == nil {
			t.Fatalf("column %s unexpectedly null", names[i])
		}
		t.Logf("%s = %q", names[i], *v)
	}
	// openGauss A mode represents DATE as TIMESTAMP at midnight.
	born := *row[7]
	if engine == "opengauss" && strings.EqualFold(params[7], "timestamp") {
		born += " 00:00:00"
	}
	if *result[0] != *row[0] || *result[1] != *row[1] || *result[2] != amount || !strings.EqualFold(*result[3], *row[3]) || !strings.Contains(*result[5], ".123456") || !strings.Contains(*result[6], ".654321") || *result[7] != born {
		t.Error("numeric, binary or temporal value changed on read")
	}
	if engine == "opengauss" && *result[5] != *row[5] {
		t.Error("local timestamp changed while binding without an offset")
	}
	var payload struct{ Key string }
	if json.Unmarshal([]byte(*result[4]), &payload) != nil || payload.Key != "中文" {
		t.Errorf("JSON object became %q", *result[4])
	}
	edit := p.DBRequest{Action: "query", SQL: "UPDATE " + table + " SET label=? WHERE " + strings.Join(where, " AND "), ParamTypes: append([]string{"VARCHAR"}, params...), Params: append([]*string{val("已修改")}, result...)}
	if got := run(t, s, edit); got.Affected != 1 {
		t.Errorf("optimistic edit matched %d rows", got.Affected)
	}
	if got := run(t, s, edit); got.Affected != 0 {
		t.Error("stale edit overwrote newer value")
	}
	if engine != "sqlite" {
		bad := p.DBRequest{Action: "query", SQL: "UPDATE " + table + " SET stamp=?", Params: []*string{val("2025-02-29 04:05:06")}, ParamTypes: []string{"TIMESTAMP(6)"}}
		if _, err := s.Call(t.Context(), bad); err == nil {
			t.Error("an invalid date was silently normalized")
		}
	}
}
