// Package dbnative adapts non-JDBC protocols to the same request, result and
// metadata contract used by the desktop and Agent connection pools.
package dbnative

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

var (
	unsupported   = errors.New("当前数据库不支持此操作")
	readOnlyError = errors.New("当前连接只读，不能执行此命令")
)

type adapter interface {
	open(context.Context) (p.DBResponse, error)
	run(context.Context, p.DBRequest, bool) (p.DBResponse, error)
	close()
}

type Session struct {
	backend  adapter
	readOnly bool
	life     context.Context
	stop     context.CancelFunc
	once     sync.Once
	pages    map[string]p.DBResponse // protected by the pool's exclusive reservation
}

func Open(ctx context.Context, e agentwire.DatabaseEndpoint, checkTarget func(string, int) error) (*Session, p.DBResponse, error) {
	var empty p.DBResponse
	host := strings.TrimSuffix(strings.TrimPrefix(e.Host, "["), "]")
	if host == "" || e.Port < 1 || e.Port > 65535 || len(host) > 255 || strings.ContainsAny(host, " /\\@?#,\x00\r\n\t%[]") ||
		(strings.Contains(host, ":") && net.ParseIP(host) == nil) || (e.Engine != "redis" && len(e.Options) != 0) {
		return nil, empty, errors.New("无效的原生数据库地址或参数")
	}
	addr := net.JoinHostPort(host, strconv.Itoa(e.Port))
	var cfg *tls.Config
	if e.SSL {
		cfg = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
		if e.TrustedCertificate != "" {
			cfg.RootCAs = x509.NewCertPool()
			if !cfg.RootCAs.AppendCertsFromPEM([]byte(e.TrustedCertificate)) {
				return nil, empty, errors.New("无效的 TLS 证书")
			}
		}
	}
	var backend adapter
	var err error
	switch e.Engine {
	case "mongodb":
		backend, err = newMongo(addr, e, cfg)
	case "redis":
		backend, err = newRedis(addr, e, cfg, checkTarget)
	case "elasticsearch", "influxdb":
		backend = newHTTP(addr, e, cfg)
	default:
		return nil, empty, unsupported
	}
	if err != nil {
		return nil, empty, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := backend.open(ctx)
	if err != nil {
		backend.close()
		if e.Password != "" {
			err = errors.New(strings.ReplaceAll(err.Error(), e.Password, "***"))
		}
		if e.SentinelPassword != "" {
			err = errors.New(strings.ReplaceAll(err.Error(), e.SentinelPassword, "***"))
		}
		return nil, empty, err
	}
	life, stop := context.WithCancel(context.Background())
	res.ReadOnly = e.ReadOnly
	return &Session{backend: backend, life: life, stop: stop, readOnly: e.ReadOnly, pages: make(map[string]p.DBResponse)}, res, nil
}

func (s *Session) Done() <-chan struct{} { return s.life.Done() }

func (s *Session) Abort() { s.stop() }

func (s *Session) Close() { s.once.Do(func() { s.stop(); s.backend.close() }) }

// A query is run only once. Buffer at most one protocol frame per cursor
// and return pages from that snapshot, never by replaying commands.
func (s *Session) Call(parent context.Context, q p.DBRequest) (p.DBResponse, error) {
	var res p.DBResponse
	if q.Timeout <= 0 {
		q.Timeout = 30
	}
	if q.Limit <= 0 {
		q.Limit = 100
	}
	q.Limit = min(q.Limit, p.DatabasePageLimit)
	if q.Offset < 0 || q.Offset > 1<<31-1 || len(q.SQL) > p.DatabasePayloadLimit {
		return res, errors.New("请求大小或分页参数无效")
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(min(q.Timeout, 600))*time.Second)
	defer cancel()
	defer context.AfterFunc(s.life, cancel)()
	start := time.Now()
	var err error
	switch q.Action {
	case "release":
		delete(s.pages, q.Cursor)
		return res, nil
	case "fetch":
		var ok bool
		if res, ok = s.pages[q.Cursor]; !ok {
			return res, errors.New("结果分页已过期，请重新查询")
		}
		delete(s.pages, q.Cursor)
	case "validate", "catalogs", "objects", "query", "nativeRead", "pooledRead":
		res, err = s.backend.run(ctx, q, s.readOnly || q.Action != "query")
		if err != nil {
			return p.DBResponse{}, err
		}
		if data, err := json.Marshal(res); err != nil || len(data) > p.DatabasePayloadLimit-8192 {
			return p.DBResponse{}, errors.New("结果过大，请限定字段、数量或搜索范围")
		}
	default:
		return res, unsupported
	}
	if len(res.Rows) > q.Limit {
		if len(s.pages) >= 4 {
			res.Truncated = true
			res.Message = "分页缓存已满，仅显示首屏"
		} else {
			cursor := p.ID()
			rest := res
			rest.Rows = res.Rows[q.Limit:]
			s.pages[cursor] = rest
			res.Cursor = cursor
			res.More = true
		}
		res.Rows = res.Rows[:q.Limit]
	}
	res.ElapsedMS = time.Since(start).Milliseconds()
	return res, nil
}

func information(product, version, catalog string, kinds ...string) p.DBResponse {
	return p.DBResponse{Product: product, Version: version, Catalog: catalog, Metadata: &p.DBMetadata{
		Namespaces: []p.DBNamespace{{Kind: "DATABASE", Field: "catalog", Selectable: true}}, Kinds: kinds}}
}

// Filter names before slicing, including manually supplied database names.
func objects(q p.DBRequest, list []p.DBObject) p.DBResponse {
	kind := q.ObjectType
	if q.Action == "catalogs" {
		kind = "DATABASE"
	}
	search := strings.ToLower(q.Search)
	var res p.DBResponse
	for _, o := range list {
		if !strings.Contains(strings.ToLower(o.Name), search) || q.Table != "" && q.Table != o.Name {
			continue
		}
		if q.Offset > 0 {
			q.Offset--
			continue
		}
		if len(res.Objects) == q.Limit {
			res.More = true
			break
		}
		o.Type = kind
		if q.Action != "catalogs" {
			o.Catalog = q.Catalog
		}
		res.Objects = append(res.Objects, o)
	}
	return res
}

func names(q p.DBRequest, values []string) p.DBResponse {
	slices.Sort(values)
	list := make([]p.DBObject, 0, len(values))
	for _, name := range values {
		list = append(list, p.DBObject{Name: name})
	}
	return objects(q, list)
}

func cell(v any) *string {
	if v == nil {
		return nil
	}
	if s, ok := v.(string); ok {
		return &s
	}
	b, err := json.Marshal(v)
	if err != nil {
		s := fmt.Sprint(v)
		return &s
	}
	s := string(b)
	return &s
}

func table(columns []string, rows [][]any) p.DBResponse {
	res := p.DBResponse{Affected: -1}
	for _, col := range columns {
		res.Columns = append(res.Columns, p.DBColumn{Name: col, Type: "TEXT", Nullable: true, JDBCType: 12})
	}
	for _, row := range rows {
		if len(res.Rows) == p.DatabasePageLimit {
			res.Truncated = true
			break
		}
		values := make([]*string, len(columns))
		for i, v := range row[:min(len(row), len(columns))] {
			values[i] = cell(v)
		}
		res.Rows = append(res.Rows, values)
	}
	return res
}

func documents(docs []map[string]any) p.DBResponse {
	// Keep one extra row to signal truncation without expanding a large,
	// sparse document set into an unbounded matrix.
	docs = docs[:min(len(docs), p.DatabasePageLimit+1)]
	fields := make(map[string]bool)
	for _, doc := range docs {
		for k := range doc {
			fields[k] = true
		}
	}
	cols := slices.Sorted(maps.Keys(fields))
	packed := len(cols) > 128 || len(cols) == 0
	if packed {
		cols = []string{"document"}
	}
	rows := make([][]any, 0, len(docs))
	for _, doc := range docs {
		if packed {
			rows = append(rows, []any{doc})
			continue
		}
		row := make([]any, len(cols))
		for i, k := range cols {
			row[i] = doc[k]
		}
		rows = append(rows, row)
	}
	return table(cols, rows)
}
