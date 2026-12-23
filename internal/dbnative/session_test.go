package dbnative

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func TestNativeReadPolicy(t *testing.T) {
	for _, test := range []struct {
		client adapter
		sql    string
	}{
		{&redisAdapter{}, "SET a b"}, {&redisAdapter{}, "DEL a"},
		{&mongoAdapter{}, `{"aggregate":"c","pipeline":[{"$merge":"other"}]}`},
		{&mongoAdapter{}, `{"update":"c","updates":[]}`},
		{&httpAdapter{engine: "influxdb"}, "SELECT * INTO target FROM source"},
		{&httpAdapter{engine: "influxdb"}, "WRITE sample value=1"},
		{&httpAdapter{engine: "elasticsearch"}, "PUT /index/_doc/1\n{}"},
	} {
		_, err := test.client.run(t.Context(), p.DBRequest{Action: "nativeRead", SQL: test.sql}, true)
		if !errors.Is(err, readOnlyError) {
			t.Errorf("%s: %v", test.sql, err)
		}
	}
	for _, bad := range []string{"import \"http\"", "from(bucket:\"a\") |> to(bucket:\"b\")", "from(bucket:\"a\") |> filter(fn: (r) => r.x) |> other()", "buckets() |> to(bucket:\"b\")"} {
		if readFlux(bad) {
			t.Fatalf("accepted invalid Flux %s", bad)
		}
	}
	if !readFlux("buckets()") || !readFlux(`from(bucket:"dev") |> range(start: -1h) |> filter(fn: (r) => r._measurement == "to")`) {
		t.Fatal("rejected read pipeline")
	}
}

func TestNativeServerObjectsIgnoreDatabaseSelection(t *testing.T) {
	for _, tc := range []struct {
		client adapter
		kind   string
		first  string
		more   bool
	}{
		{&mongoAdapter{database: "default"}, "MONGO INFO", "buildInfo", true},
		{&redisAdapter{}, "REDIS INFO", "clients", true},
		{&httpAdapter{engine: "influxdb", database: "default"}, "INFLUX INFO", "SHOW DIAGNOSTICS", true},
		{&httpAdapter{engine: "influxdb", database: "default", v2: true}, "INFLUX INFO", "buckets()", false},
	} {
		req := p.DBRequest{Action: "objects", ObjectType: tc.kind, Catalog: "other", Limit: 1}
		page, err := tc.client.run(t.Context(), req, true)
		if err != nil || len(page.Objects) != 1 || page.More != tc.more {
			t.Fatalf("%s: %v %v", tc.kind, page, err)
		}
		o := page.Objects[0]
		if o.Name != tc.first || o.Type != tc.kind || o.Catalog != "" || o.Schema != "" {
			t.Errorf("%s: %+v", tc.kind, o)
		}
	}
}

func TestRedisPreservesQuotedArguments(t *testing.T) {
	for _, sql := range []string{`SET "book; 库" "a\"b"`, `["SET","book; 库","a\"b"]`, `SET 'book; 库' 'a"b'`} {
		args, err := redisArgs(sql)
		if err != nil || !slices.Equal(args, []string{"SET", "book; 库", `a"b`}) {
			t.Fatal(args, err)
		}
	}
	if _, err := redisArgs(`GET "broken`); err == nil {
		t.Fatal("missing quote")
	}
}

func TestElasticPagingStaysOnConfiguredServer(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/_count" {
			http.Redirect(w, r, "/redirect", http.StatusFound)
			return
		}
		io.WriteString(w, `{"hits":{"hits":[{"id":9007199254740993,"text":null},{"id":2,"text":"second"}]}}`)
	}))
	defer server.Close()
	h := newHTTP(strings.TrimPrefix(server.URL, "http://"), agentwire.DatabaseEndpoint{Engine: "elasticsearch"}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	s := &Session{backend: h, life: ctx, stop: cancel, pages: map[string]p.DBResponse{}}
	defer s.Close()
	page, err := s.Call(ctx, p.DBRequest{Action: "nativeRead", SQL: "GET /logs/_search", Limit: 1})
	if err != nil || !page.More || page.Cursor == "" || *page.Rows[0][0] != "9007199254740993" || page.Rows[0][1] != nil {
		t.Fatal(page, err)
	}
	last, err := s.Call(ctx, p.DBRequest{Action: "fetch", Cursor: page.Cursor})
	if err != nil || last.More || last.Cursor != "" || *last.Rows[0][1] != "second" || calls.Load() != 1 {
		t.Fatal(last, err)
	}
	if _, err = s.Call(ctx, p.DBRequest{Action: "fetch", Cursor: page.Cursor}); err == nil {
		t.Fatal("reused consumed cursor")
	}
	for _, bad := range []string{"GET /_count", "GET //other/_search", "GET /../_search", "DELETE /logs", "GET https://example.org/"} {
		if _, err := s.Call(ctx, p.DBRequest{Action: "nativeRead", SQL: bad}); err == nil {
			t.Errorf("unexpected success %s", bad)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("unexpected HTTP requests: %d", calls.Load())
	}
}

func TestElasticAggregationsKeepBucketsAndHits(t *testing.T) {
	const buckets = `{"top":{"buckets":[{"doc_count":3,"key":"fiction"}]}}`
	for size, hits := range []string{`[]`, `[{"_source":{"title":"sample"}}]`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"hits":{"hits":%s},"aggregations":%s}`, hits, buckets)
		}))
		h := newHTTP(strings.TrimPrefix(server.URL, "http://"), agentwire.DatabaseEndpoint{Engine: "elasticsearch"}, nil)
		sql := "POST /books/_search\n" + fmt.Sprintf(`{"size":%d,"aggs":{"top":{"terms":{"field":"genre"}}}}`, size)
		page, err := h.run(t.Context(), p.DBRequest{Action: "nativeRead", SQL: sql}, true)
		h.close()
		server.Close()
		if err != nil || len(page.Rows) != 1 || len(page.Columns) != 2 ||
			page.Columns[0].Name != "aggregations" || page.Columns[1].Name != "hits" {
			t.Fatalf("aggregation response: %+v %v", page, err)
		}
		row := page.Rows[0]
		if row[0] == nil || *row[0] != buckets || row[1] == nil || *row[1] != `{"hits":`+hits+`}` {
			t.Fatalf("lost aggregations or hits for %s", hits)
		}
	}
}

func TestInfluxSearchBeyondFirstPage(t *testing.T) {
	var csv, json strings.Builder
	csv.WriteString(",result,table,_value\n")
	json.WriteString(`{"results":[{"series":[{"columns":["name"],"values":[`)
	for i := 0; i <= p.DatabasePageLimit; i++ {
		fmt.Fprintf(&csv, ",_result,0,item%d\n", i)
		if i > 0 {
			json.WriteByte(',')
		}
		fmt.Fprintf(&json, `["item%d"]`, i)
	}
	json.WriteString(`]}]}]}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/query" {
			io.WriteString(w, csv.String())
		} else {
			io.WriteString(w, json.String())
		}
	}))
	defer server.Close()
	h := newHTTP(strings.TrimPrefix(server.URL, "http://"), agentwire.DatabaseEndpoint{Engine: "influxdb", Database: "dev"}, nil)
	defer h.close()
	name := fmt.Sprintf("item%d", p.DatabasePageLimit)
	for _, v2 := range []bool{false, true} {
		h.v2 = v2
		page, err := h.influx(t.Context(), p.DBRequest{Action: "objects", ObjectType: "MEASUREMENT", Limit: 1, Search: name}, true)
		if err != nil || len(page.Objects) != 1 || page.Objects[0].Name != name || page.More {
			t.Fatalf("v2=%v: %v %v", v2, page.Objects, err)
		}
	}
}

func TestAbortCancelsHTTP(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done() }))
	defer server.Close()
	h := newHTTP(strings.TrimPrefix(server.URL, "http://"), agentwire.DatabaseEndpoint{Engine: "elasticsearch"}, nil)
	ctx, stop := context.WithCancel(t.Context())
	s := &Session{backend: h, life: ctx, stop: stop}
	defer s.Close()
	finished := make(chan error, 1)
	go func() {
		_, err := s.Call(t.Context(), p.DBRequest{Action: "query", SQL: "GET /_cluster/health"})
		finished <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request not started")
	}
	s.Abort()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("request not canceled")
	}
}
