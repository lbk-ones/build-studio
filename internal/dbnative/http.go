package dbnative

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

type httpAdapter struct {
	client                                 *http.Client
	base, engine, database, user, password string
	v2                                     bool
}

func newHTTP(addr string, e agentwire.DatabaseEndpoint, cfg *tls.Config) *httpAdapter {
	scheme := "http"
	if cfg != nil {
		scheme = "https"
	}
	transport := &http.Transport{TLSClientConfig: cfg, IdleConnTimeout: time.Minute, MaxConnsPerHost: 1}
	return &httpAdapter{base: scheme + "://" + addr, engine: e.Engine, database: e.Database, user: e.User, password: e.Password,
		client: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (h *httpAdapter) close() { h.client.CloseIdleConnections() }

func (h *httpAdapter) request(ctx context.Context, method, path, body, content string) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, method, h.base+path, strings.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	if h.v2 {
		req.Header.Set("Authorization", "Token "+h.password)
	} else if h.user != "" || h.password != "" {
		req.SetBasicAuth(h.user, h.password)
	}
	if content != "" {
		req.Header.Set("Content-Type", content)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, p.DatabasePayloadLimit+1))
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := strings.TrimSpace(string(data[:min(1024, len(data))]))
		if h.password != "" {
			detail = strings.ReplaceAll(detail, h.password, "***")
		}
		return nil, nil, fmt.Errorf("%s %s", resp.Status, detail)
	}
	if len(data) > p.DatabasePayloadLimit {
		return nil, nil, errors.New("结果过大，请限制查询返回的字段或数量")
	}
	return data, resp.Header, nil
}

func (h *httpAdapter) json(ctx context.Context, method, path, body string, target any) error {
	data, _, err := h.request(ctx, method, path, body, "application/json")
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return dec.Decode(target)
}

func (h *httpAdapter) open(ctx context.Context) (p.DBResponse, error) {
	if h.engine == "influxdb" {
		return h.openInflux(ctx)
	}
	var info struct {
		Version struct{ Number string }
		Cluster string `json:"cluster_name"`
	}
	if err := h.json(ctx, "GET", "/", "", &info); err != nil {
		return p.DBResponse{}, err
	}
	if info.Version.Number == "" {
		return p.DBResponse{}, errors.New("未识别到 Elasticsearch 服务")
	}
	res := information("Elasticsearch", info.Version.Number, "", "ES INDEX", "ALIAS", "NODE")
	res.Metadata.Namespaces = []p.DBNamespace{{Kind: "CLUSTER", Name: info.Cluster, Field: "context"}}
	res.Metadata.Globals = map[string]string{"NODE": "server"}
	return res, nil
}

func (h *httpAdapter) run(ctx context.Context, q p.DBRequest, ro bool) (p.DBResponse, error) {
	if q.Action == "validate" {
		path := "/"
		if h.engine == "influxdb" {
			path = "/ping"
		}
		_, _, err := h.request(ctx, "GET", path, "", "")
		return p.DBResponse{}, err
	}
	if h.engine == "influxdb" {
		return h.influx(ctx, q, ro)
	}
	return h.elastic(ctx, q, ro)
}

var (
	esCommand = regexp.MustCompile("(?is)^(GET|POST|PUT|DELETE)\\s+(/\\S*)\\s*(.*)$")
	esRead    = regexp.MustCompile("^/(?:_cluster/health|_cat/(?:indices|nodes|aliases)|(?:[^/]+/)?(?:_search|_count|_mapping|_settings|_stats)|[^/]+/_doc/[^/]+)?$")
	esWrite   = regexp.MustCompile("^/[^_./][^/]*(?:/_(?:doc|create|update)(?:/[^/]+)?|/_mapping)?$")
)

func (h *httpAdapter) elastic(ctx context.Context, q p.DBRequest, ro bool) (p.DBResponse, error) {
	var res p.DBResponse
	if q.Action == "objects" {
		var path, key, detail string
		switch q.ObjectType {
		case "ES INDEX":
			path, key, detail = "indices", "index", "health"
		case "ALIAS":
			path, key, detail = "aliases", "alias", "index"
		case "NODE":
			q.Catalog = ""
			path, key, detail = "nodes", "name", "version"
		default:
			return res, unsupported
		}
		var entries []map[string]string
		if err := h.json(ctx, "GET", "/_cat/"+path+"?format=json&h="+key+","+detail+"&s="+key, "", &entries); err != nil {
			return res, err
		}
		var list []p.DBObject
		for _, entry := range entries {
			name := entry[key]
			if len(list) > 0 && list[len(list)-1].Name == name {
				continue
			}
			list = append(list, p.DBObject{Name: name, Comment: entry[detail]})
		}
		return objects(q, list), nil
	}
	m := esCommand.FindStringSubmatch(strings.TrimSpace(q.SQL))
	if m == nil {
		return res, errors.New("请输入方法、路径和可选 JSON，例如 GET /_cluster/health")
	}
	method := strings.ToUpper(m[1])
	u, err := url.ParseRequestURI(m[2])
	if err != nil || u.Host != "" || strings.ContainsAny(u.Path, "\\\r\n%") || strings.Contains(u.Path, "..") || strings.Contains(u.Path, "//") {
		return res, errors.New("无效的 Elasticsearch API 路径")
	}
	read := method == "GET" && esRead.MatchString(u.Path) || method == "POST" && esRead.MatchString(u.Path) && (strings.HasSuffix(u.Path, "/_search") || strings.HasSuffix(u.Path, "/_count"))
	if !read {
		if ro {
			return res, readOnlyError
		}
		if method == "GET" || !esWrite.MatchString(u.Path) {
			return res, unsupported
		}
	}
	if m[3] != "" && !json.Valid([]byte(m[3])) {
		return res, errors.New("请求体不是有效 JSON")
	}
	if strings.HasPrefix(u.Path, "/_cat/") {
		values := u.Query()
		values.Set("format", "json")
		u.RawQuery = values.Encode()
	}
	var value any
	if err = h.json(ctx, method, u.RequestURI(), m[3], &value); err != nil {
		return res, err
	}
	// A create-index timeout can still return HTTP 200. Acknowledgement
	// concerns the cluster state; shard readiness is a separate outcome.
	if method == "PUT" && strings.Count(u.Path, "/") == 1 {
		doc, _ := value.(map[string]any)
		if doc["acknowledged"] != true {
			return res, errors.New("Elasticsearch 未确认索引创建结果，请刷新索引列表核对后再重试")
		}
		res = documents([]map[string]any{doc})
		if doc["shards_acknowledged"] == false {
			res.Message = "索引已创建，分片尚未全部就绪，请稍后检查索引状态"
		}
		return res, nil
	}
	if doc, ok := value.(map[string]any); ok {
		// Aggregations are siblings of hits. Preserve both in one response
		// row, including size: 0 queries where hits.hits is empty.
		_, aggregated := doc["aggregations"]
		hits, _ := doc["hits"].(map[string]any)
		if rows, ok := hits["hits"].([]any); ok && !aggregated {
			value = rows
		} else {
			return documents([]map[string]any{doc}), nil
		}
	}
	if rows, ok := value.([]any); ok {
		docs := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			if doc, ok := row.(map[string]any); ok {
				docs = append(docs, doc)
			}
		}
		return documents(docs), nil
	}
	return res, unsupported
}
