package studio

import (
	"slices"
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

func TestDatabaseIRISNative(t *testing.T) {
	d, cfg := openNativeDatabase(t, "iris")
	if cfg.SSL {
		other, err := GenerateAgentCertificate(cfg.Host, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		profiles, err := d.s.DatabaseProfiles()
		if err != nil || len(profiles) != 2 {
			t.Fatal("IRIS test profiles", err)
		}
		profile := profiles[0]
		profile.ID, profile.TrustedCertificate = "", other.PEM
		if _, err := d.s.DatabaseTest(t.Context(), DatabaseSettings{Profile: profile, Password: cfg.Password}); err == nil {
			t.Fatal("IRIS accepted an unrelated TLS certificate")
		}
		t.Log("IRIS TLS connection succeeded and rejected an unrelated certificate")
	}
	name := "bs_iris_" + p.ID()[:8]
	view, index := name+"_v", name+"_ix"
	d.create("CREATE TABLE "+name+` (
		id INTEGER NOT NULL PRIMARY KEY,
		city VARCHAR(64) DEFAULT 'O''Brien',
		amount DECIMAL(18,2) DEFAULT 19.95,
		created DATE DEFAULT CURRENT_DATE
	)`, "DROP TABLE "+name)
	d.exec("CREATE INDEX " + index + " ON " + name + " (city,amount)")
	d.exec("INSERT INTO " + name + " (id) VALUES (1)")
	d.check("SELECT city FROM "+name+" WHERE id=1", "O'Brien")
	d.exec("INSERT OR UPDATE " + name + " (id,city) VALUES (1,'杭州')")
	d.exec("INSERT OR UPDATE " + name + " (id,city,amount) VALUES (2,'杭州滨江',12.34)")
	d.check("SELECT TOP 1 city FROM "+name+" WHERE city %STARTSWITH '杭州' ORDER BY amount", "杭州滨江")
	d.check("SELECT COUNT(%ID) FROM "+name, "2")
	d.check("SELECT SUM(amount) FROM "+name, "32.29")
	d.check("SELECT $PIECE('left;right',';',2)", "right")
	d.check("SELECT $LENGTH('abcdef')", "6")
	if ns := cellAt(d.read("SELECT $NAMESPACE"), 0, 0); ns == "" || cfg.Database != "" && !strings.EqualFold(ns, cfg.Database) {
		t.Fatalf("IRIS namespace %q, expected %q", ns, cfg.Database)
	}
	if plan := cellAt(d.read("EXPLAIN SELECT * FROM "+name+" WHERE id=1"), 0, 0); !strings.Contains(plan, "<plan") {
		t.Fatalf("missing IRIS XML plan: %s", plan)
	}
	d.denied("INSERT OR UPDATE " + name + " (id,city) VALUES (3,'blocked')")
	d.denied("DELETE FROM " + name)
	d.check("SELECT COUNT(*) FROM "+name, "2")

	// IRIS can return SQLUSER from the session and SQLUser in the metadata.
	q := p.DBRequest{Action: "tables", Schema: strings.ToUpper(d.reader.Schema), Search: name}
	found := d.call(d.reader.SessionID, q)
	if len(found.Objects) != 1 || !strings.EqualFold(found.Objects[0].Name, name) {
		t.Fatalf("IRIS table discovery: %+v", found.Objects)
	}
	q = p.DBRequest{Action: "describe", Schema: q.Schema, Table: name, ObjectType: "TABLE"}
	meta := d.call(d.reader.SessionID, q)
	if len(meta.Columns) != 4 || !meta.Columns[0].PrimaryKey ||
		!slices.ContainsFunc(meta.Indexes, func(i p.DBIndex) bool {
			return strings.EqualFold(i.Name, index) && !i.Unique && strings.EqualFold(strings.Join(i.Columns, ","), "city,amount")
		}) {
		t.Fatalf("IRIS columns or composite index: %+v %+v", meta.Columns, meta.Indexes)
	}
	q.Action = "ddl"
	ddl := d.call(d.reader.SessionID, q)
	if ddl.NativeDDL || ddl.Message == "" {
		t.Fatal("a JDBC table reconstruction must be labelled")
	}
	for _, fragment := range []string{"PRIMARY KEY", "DEFAULT 'O''Brien'", "DEFAULT 19.95", "DEFAULT CURRENT_DATE", "CREATE INDEX"} {
		if !strings.Contains(ddl.DDL, fragment) {
			t.Fatalf("missing %s in %s", fragment, ddl.DDL)
		}
	}
	// The JDBC metadata includes ObjectScript defaults. Exercise the reconstructed
	// SQL, including quoting a single quote in a string default.
	copyName := name + "_copy"
	create, _, ok := strings.Cut(ddl.DDL, ";\n")
	if !ok || !strings.Contains(create, `"`+name+`"`) {
		t.Fatalf("missing IRIS table definition: %s", ddl.DDL)
	}
	d.create(strings.Replace(create, `"`+name+`"`, `"`+copyName+`"`, 1), "DROP TABLE "+copyName)
	d.exec("INSERT INTO " + copyName + " (id) VALUES (5)")
	d.check("SELECT city FROM "+copyName+" WHERE amount=19.95 AND created IS NOT NULL", "O'Brien")
	d.create("CREATE VIEW "+view+` (code,"City Name") AS SELECT id,city FROM `+name+" WHERE amount>15", "DROP VIEW "+view)
	q.Table, q.ObjectType = view, "VIEW"
	definition := d.call(d.reader.SessionID, q)
	if !definition.NativeDDL || !strings.Contains(definition.DDL, "CREATE VIEW") ||
		!strings.Contains(definition.DDL, `"City Name"`) || !strings.Contains(definition.DDL, name) {
		t.Fatalf("missing IRIS view definition: %s", definition.DDL)
	}
	d.check(`SELECT "City Name" FROM `+view, "杭州")
	// Recreate the view under a new name to verify column aliases and AS.
	replica := view + "_copy"
	sql := strings.Replace(definition.DDL, `"`+view+`"`, `"`+replica+`"`, 1)
	if sql == definition.DDL {
		t.Fatalf("view name missing: %s", definition.DDL)
	}
	d.create(sql, "DROP VIEW "+replica)
	d.check(`SELECT "City Name" FROM `+replica, "杭州")
	t.Log("IRIS upsert, TOP, %ID, %STARTSWITH, ObjectScript functions, EXPLAIN, composite index, defaults, view DDL replay and read-only checks passed")
}
