package studio

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"build-studio/internal/agentruntime"
	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
)

// Test the same explicit create commands as the object browser, including
// an empty index/collection that must be visible before the first document.
func TestNativeCreateObject(t *testing.T) {
	cfg := databaseServerFixture(t, "")
	if cfg.Probe != "" || cfg.ReadOnly || (cfg.Engine != "mongodb" && cfg.Engine != "elasticsearch") {
		t.Skip("requires a writable MongoDB or Elasticsearch test service")
	}
	s, node, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{
		Enabled: true, AllowedHosts: []string{net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))},
	})
	for _, target := range []string{agentruntime.LocalDatabaseID, node} {
		t.Run(target, func(t *testing.T) {
			_, opened := connectTestDatabase(t, s, target, cfg)
			ro := cfg
			ro.ReadOnly = true
			_, restricted := connectTestDatabase(t, s, target, ro)
			run := func(req p.DBRequest) p.DBResponse {
				t.Helper()
				res, err := s.DatabaseRun(t.Context(), opened.SessionID, req)
				if err != nil || res.Error != "" {
					t.Fatalf("%s: %v %s", req.Action, err, res.Error)
				}
				return res
			}
			for _, custom := range []bool{false, true} {
				name := "bs_create_" + p.ID()[:16] + "_测试"
				path := "/" + url.PathEscape(name)
				kind, create, drop, duplicate := "ES INDEX", "PUT "+path+"\n{}", "DELETE "+path, "resource_already_exists_exception"
				catalog := opened.Catalog
				if cfg.Engine == "mongodb" {
					kind, duplicate = "COLLECTION", "NamespaceExists"
					if cfg.Catalog != "" {
						catalog = cfg.Catalog
					}
					options := ""
					if custom {
						options = `"validator":{"value":{"$type":"number"}},`
					}
					create = fmt.Sprintf(`{"create":%q,%s"$db":%q}`, name, options, catalog)
					drop = fmt.Sprintf(`{"drop":%q,"$db":%q}`, name, catalog)
				} else if custom {
					create = "PUT " + path + "\n" + `{"settings":{"number_of_shards":1,"number_of_replicas":0},"mappings":{"properties":{"value":{"type":"keyword"}}}}`
				}
				list := p.DBRequest{Action: "objects", Catalog: catalog, ObjectType: kind, Table: name}
				if len(run(list).Objects) != 0 {
					t.Fatalf("unexpected existing test object %s", name)
				}
				for action, session := range map[string]string{"nativeRead": opened.SessionID, "query": restricted.SessionID} {
					res, err := s.DatabaseRun(t.Context(), session, p.DBRequest{Action: action, SQL: create})
					if !strings.Contains(fmt.Sprint(err)+res.Error, "只读") {
						t.Fatalf("%s should refuse create: %v %s", action, err, res.Error)
					}
				}
				req := p.DBRequest{Action: "query", SQL: create}
				run(req)
				defer run(p.DBRequest{Action: "query", SQL: drop})
				objects := run(list).Objects
				if len(objects) != 1 || objects[0].Name != name || objects[0].Catalog != catalog {
					t.Fatalf("created object missing from %q: %+v", catalog, objects)
				}
				if catalog != opened.Catalog {
					list.Catalog = opened.Catalog
					if len(run(list).Objects) != 0 {
						t.Fatal("created a collection in the connection default database")
					}
				}
				if cfg.Engine == "mongodb" {
					// Identical create commands are idempotent on MongoDB 7.
					// Incompatible options must still surface the server error.
					req.SQL = fmt.Sprintf(`{"create":%q,"capped":true,"size":4096,"$db":%q}`, name, catalog)
				}
				res, err := s.DatabaseRun(t.Context(), opened.SessionID, req)
				if !strings.Contains(fmt.Sprint(err)+res.Error, duplicate) {
					t.Errorf("duplicate create not reported: %v %s", err, res.Error)
				}
			}
		})
	}
}

// Use only disposable services. The fixture database/bucket must exist.
func TestNativeDatabase(t *testing.T) {
	cfg := databaseServerFixture(t, "")
	if !dbdrivers.NativeEngine(cfg.Engine) || cfg.Probe != "" || cfg.ReadOnly {
		t.Skip("requires writable native service")
	}
	allowed := append([]string{net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))}, cfg.AllowedHosts...)
	s, node, _ := databaseTestAgent(t, agentruntime.DatabaseConfig{
		Enabled: true, AllowedHosts: allowed,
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
				snapshot := call(p.DBRequest{Action: "nativeRead", SQL: "INFO", ObjectType: "REDIS MONITOR", Limit: 1000})
				if len(snapshot.Rows) == 0 || snapshot.Columns[0].Name != "node" || cellAt(snapshot, 0, 1) == "" {
					t.Fatal("missing Redis monitoring data")
				}
				t.Logf("Redis mode=%q, monitored nodes=%d", cfg.Options["redisMode"], len(snapshot.Rows))
				if cfg.Options["redisMode"] == "cluster" {
					if len(snapshot.Rows) < 2 || len(call(p.DBRequest{Action: "catalogs"}).Objects) != 1 {
						t.Fatal("expected a multi-primary cluster with only DB 0")
					}
					if _, err := s.DatabaseRun(t.Context(), info.SessionID, p.DBRequest{Action: "nativeRead", SQL: "@1 PING"}); err == nil {
						t.Fatal("cluster accepted DB 1")
					}
					for i := 0; i < 20; i++ {
						key := fmt.Sprintf("%s:{%d}:带 空格", name, i)
						call(p.DBRequest{Action: "query", SQL: fmt.Sprintf("SET %q value EX 90", key)})
						defer call(p.DBRequest{Action: "query", SQL: fmt.Sprintf("DEL %q", key)})
					}
					keys := make(map[string]bool)
					for offset := 0; offset < 20; offset += 5 {
						page := call(p.DBRequest{Action: "objects", ObjectType: "KEY", Search: name + ":", Offset: offset, Limit: 5})
						for _, key := range page.Objects {
							keys[key.Name] = true
						}
					}
					if len(keys) != 20 {
						t.Fatalf("cross-shard SCAN returned %d keys", len(keys))
					}
				} else if len(call(p.DBRequest{Action: "catalogs"}).Objects) > 1 {
					key := name + ":空 格"
					for i := 0; i < 2; i++ {
						call(p.DBRequest{Action: "query", SQL: fmt.Sprintf("@%d SET %q %d EX 90", i, key, i)})
						defer call(p.DBRequest{Action: "query", SQL: fmt.Sprintf("@%d DEL %q", i, key)})
					}
					for i := 0; i < 2; i++ {
						page := call(p.DBRequest{Action: "nativeRead", SQL: fmt.Sprintf("@%d GET %q", i, key)})
						if cellAt(page, 0, 0) != strconv.Itoa(i) {
							t.Fatal("Redis logical databases mixed")
						}
					}
				}
				name += "_hash"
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
