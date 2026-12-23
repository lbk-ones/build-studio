package studio

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"

	"build-studio/internal/agentruntime"
	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
)

// Use only disposable services. The fixture database/bucket must exist.
func TestNativeDatabase(t *testing.T) {
	cfg := databaseServerFixture(t, "")
	if !dbdrivers.NativeEngine(cfg.Engine) || cfg.Probe != "" || cfg.ReadOnly {
		t.Skip("requires writable native service")
	}
	s, node, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{
		Enabled: true, AllowedHosts: []string{net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))},
	})
	for _, target := range []string{agentruntime.LocalDatabaseID, node} {
		t.Run(target, func(t *testing.T) {
			_, info := connectTestDatabase(t, s, target, cfg)
			if info.Metadata == nil || len(info.Metadata.Kinds) == 0 || info.MaxConnections != 1 {
				t.Fatalf("unexpected native capabilities: %+v", info.Metadata)
			}
			call := func(req p.DBRequest) p.DBResponse {
				t.Helper()
				res, err := s.DatabaseRun(t.Context(), info.SessionID, req)
				if err != nil || res.Error != "" {
					t.Fatalf("%s %s: %v %s", req.Action, req.ObjectType, err, res.Error)
				}
				return res
			}
			if cfg.Engine != "elasticsearch" {
				call(p.DBRequest{Action: "catalogs"})
			}
			name := "bs_" + strings.ToLower(p.ID()[:10])
			var write, query, cleanup, kind string
			switch cfg.Engine {
			case "redis":
				kind = "KEY"
				write = "HSET " + name + " a 1 b 2"
				query = fmt.Sprintf("@%s HGETALL %q", info.Catalog, name)
				cleanup = "DEL " + name
			case "mongodb":
				kind = "COLLECTION"
				write = fmt.Sprintf(`{"insert":%q,"documents":[{"value":1},{"value":2}]}`, name)
				query = fmt.Sprintf(`{"find":%q,"filter":{},"limit":100,"$db":%q}`, name, info.Catalog)
				cleanup = fmt.Sprintf(`{"drop":%q}`, name)
			case "elasticsearch":
				kind = "ES INDEX"
				write = "PUT /" + name + "/_doc/1?refresh=true\n{\"value\":1}"
				query = "GET /" + name + "/_search?size=50"
				cleanup = "DELETE /" + name
			case "influxdb":
				kind = "MEASUREMENT"
				write = "WRITE " + name + " value=1"
				query = fmt.Sprintf("SELECT * FROM %q..%q ORDER BY time DESC LIMIT 100", info.Catalog, name)
				cleanup = "DROP MEASUREMENT " + name
				if strings.HasPrefix(info.Version, "2.") {
					query = fmt.Sprintf(`from(bucket: %q) |> range(start: -24h) |> filter(fn: (r) => r._measurement == %q) |> limit(n: 100)`, cfg.Database, name)
					cleanup = "" // disposable test bucket
				}
			}
			call(p.DBRequest{Action: "query", SQL: write})
			if cleanup != "" {
				defer call(p.DBRequest{Action: "query", SQL: cleanup})
			}
			if cfg.Engine == "mongodb" {
				view := name + "_view"
				call(p.DBRequest{Action: "query", SQL: fmt.Sprintf(`{"create":%q,"viewOn":%q,"pipeline":[]}`, view, name)})
				defer call(p.DBRequest{Action: "query", SQL: fmt.Sprintf(`{"drop":%q}`, view)})
				list := call(p.DBRequest{Action: "objects", Catalog: info.Catalog, ObjectType: "MONGO VIEW", Search: view})
				if len(list.Objects) != 1 || list.Objects[0].Name != view || list.Objects[0].Catalog != info.Catalog {
					t.Fatalf("missing MongoDB view: %+v", list.Objects)
				}
				preview := fmt.Sprintf(`{"find":%q,"filter":{},"limit":100,"$db":%q}`, view, info.Catalog)
				if len(call(p.DBRequest{Action: "nativeRead", SQL: preview}).Rows) != 2 {
					t.Fatal("missing MongoDB view results")
				}
			}
			page := call(p.DBRequest{Action: "nativeRead", SQL: query, Limit: 1})
			if len(page.Rows) != 1 || len(page.Columns) == 0 {
				t.Fatalf("missing row for %s", query)
			}
			if cfg.Engine == "redis" || cfg.Engine == "mongodb" {
				if page.Cursor == "" || len(call(p.DBRequest{Action: "fetch", Cursor: page.Cursor, Limit: 1}).Rows) != 1 {
					t.Fatal("missing second row")
				}
			}
			for _, k := range info.Metadata.Kinds {
				req := p.DBRequest{Action: "objects", Catalog: info.Catalog, ObjectType: k}
				if k == kind {
					req.Search = name
				}
				objects := call(req).Objects
				if k == kind && (len(objects) != 1 || objects[0].Name != name) {
					t.Fatalf("missing test object in %s: %+v", k, objects)
				}
			}
			// A generated preview may never write, even in a writable workspace.
			if r, err := s.DatabaseRun(t.Context(), info.SessionID, p.DBRequest{Action: "nativeRead", SQL: write}); err == nil && r.Error == "" {
				t.Fatal("preview was allowed to write")
			}
			cfgRO := cfg
			cfgRO.ReadOnly = true
			_, ro := connectTestDatabase(t, s, target, cfgRO)
			if r, err := s.DatabaseRun(t.Context(), ro.SessionID, p.DBRequest{Action: "query", SQL: write}); err == nil && r.Error == "" {
				t.Fatal("read-only write allowed")
			}
			if r, err := s.DatabaseRun(t.Context(), ro.SessionID, p.DBRequest{Action: "query", SQL: query}); err != nil || len(r.Rows) == 0 {
				t.Fatalf("read-only query failed: %v %s", err, r.Error)
			}
		})
	}
}
