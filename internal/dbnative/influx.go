package dbnative

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	p "build-studio/pkg/agentprotocol"
)

func (h *httpAdapter) openInflux(ctx context.Context) (p.DBResponse, error) {
	_, headers, err := h.request(ctx, "GET", "/ping", "", "")
	if err != nil {
		return p.DBResponse{}, err
	}
	version := strings.TrimPrefix(headers.Get("X-Influxdb-Version"), "v")
	if !strings.HasPrefix(version, "1.") && !strings.HasPrefix(version, "2.") {
		return p.DBResponse{}, errors.New("此连接支持 InfluxDB 1.x 和 2.x")
	}
	h.v2 = strings.HasPrefix(version, "2.")
	res := information("InfluxDB", version, h.database, "MEASUREMENT", "INFLUX INFO")
	res.Metadata.Globals = map[string]string{"INFLUX INFO": "server"}
	if h.v2 {
		res.Metadata.Namespaces[0].Kind = "BUCKET"
		if h.user == "" || h.password == "" {
			return res, errors.New("InfluxDB 2.x 请填写组织和 Token")
		}
		var buckets struct{ Buckets []struct{ Name string } }
		err = h.json(ctx, "GET", "/api/v2/buckets?limit=1&org="+url.QueryEscape(h.user), "", &buckets)
	} else {
		res.Metadata.Kinds = append(res.Metadata.Kinds, "RETENTION POLICY")
		_, err = h.influxQL(ctx, p.DBRequest{SQL: "SHOW DATABASES"}, true)
	}
	return res, err
}

func (h *httpAdapter) influx(ctx context.Context, q p.DBRequest, ro bool) (p.DBResponse, error) {
	var res p.DBResponse
	if q.Action == "objects" && q.ObjectType == "INFLUX INFO" {
		q.Catalog = ""
		if h.v2 {
			return names(q, []string{"buckets()"}), nil
		}
		return names(q, []string{"SHOW DIAGNOSTICS", "SHOW STATS"}), nil
	}
	if q.Catalog == "" {
		q.Catalog = h.database
	}
	if q.Action == "catalogs" || q.Action == "objects" {
		if h.v2 && q.Action == "catalogs" {
			var list []string
			for {
				var buckets struct{ Buckets []struct{ Name string } }
				path := "/api/v2/buckets?org=" + url.QueryEscape(h.user) + "&limit=100&offset=" + strconv.Itoa(len(list))
				if err := h.json(ctx, "GET", path, "", &buckets); err != nil {
					return res, err
				}
				for _, bucket := range buckets.Buckets {
					list = append(list, bucket.Name)
				}
				if len(buckets.Buckets) < 100 {
					break
				}
			}
			return names(q, list), nil
		}
		if q.Action == "catalogs" {
			q.SQL, q.Catalog = "SHOW DATABASES", ""
		} else if q.Catalog == "" {
			return res, errors.New("请先选择数据库或 Bucket")
		} else if q.ObjectType == "MEASUREMENT" {
			if h.v2 {
				bucket, _ := json.Marshal(q.Catalog)
				if strings.Contains(q.Catalog, "${") {
					return res, unsupported
				}
				q.SQL = "import \"influxdata/influxdb/schema\"\nschema.measurements(bucket: " + string(bucket) + ", start: 0)"
				return h.flux(ctx, q)
			}
			q.SQL = "SHOW MEASUREMENTS"
		} else if q.ObjectType == "RETENTION POLICY" && !h.v2 {
			q.SQL = "SHOW RETENTION POLICIES"
		} else {
			return res, unsupported
		}
		return h.influxQL(ctx, q, true)
	}
	sql := strings.TrimSpace(q.SQL)
	if strings.HasPrefix(strings.ToUpper(sql), "WRITE ") {
		if ro {
			return res, readOnlyError
		}
		if q.Catalog == "" {
			return res, errors.New("请配置写入的数据库或 Bucket")
		}
		path := "/write?db=" + url.QueryEscape(q.Catalog)
		if h.v2 {
			path = "/api/v2/write?org=" + url.QueryEscape(h.user) + "&bucket=" + url.QueryEscape(q.Catalog)
		}
		_, _, err := h.request(ctx, "POST", path, strings.TrimSpace(sql[6:]), "text/plain")
		return p.DBResponse{Affected: -1, Message: "写入成功"}, err
	}
	if h.v2 {
		if !readFlux(sql) {
			return res, errors.New("请使用 buckets()、from 开头的只读 Flux 管道，或 WRITE 加行协议数据")
		}
		return h.flux(ctx, q)
	}
	return h.influxQL(ctx, q, ro)
}

// Accept only read pipelines. Don't allow imports, aliases, interpolation
// or arbitrary output functions under a read-only Agent policy.
var fluxStep = regexp.MustCompile("^(range|filter|keep|drop|sort|limit|tail|first|last|count|mean|sum|max|min|group|aggregateWindow|pivot|yield|distinct)\\s*\\(")
var fluxString = regexp.MustCompile("\"([^\"\\\\]|\\\\.)*\"")
var fluxUnsafe = regexp.MustCompile(`\b(to|import|option|die|experimental|http)\b`)

func readFlux(sql string) bool {
	if sql == "buckets()" {
		return true
	}
	if !strings.HasPrefix(sql, "from(") || strings.Contains(sql, "${") {
		return false
	}
	clean := fluxString.ReplaceAllString(sql, "")
	if strings.ContainsAny(clean, "{}\";") || strings.Contains(clean, "//") || strings.Contains(clean, "/*") {
		return false
	}
	for i, step := range strings.Split(clean, "|>") {
		if i > 0 && !fluxStep.MatchString(strings.TrimSpace(step)) {
			return false
		}
	}
	return !fluxUnsafe.MatchString(clean)
}

func (h *httpAdapter) flux(ctx context.Context, q p.DBRequest) (p.DBResponse, error) {
	var res p.DBResponse
	payload, err := json.Marshal(map[string]any{"query": q.SQL, "type": "flux", "dialect": map[string]any{"annotations": []string{}}})
	if err != nil {
		return res, err
	}
	data, _, err := h.request(ctx, "POST", "/api/v2/query?org="+url.QueryEscape(h.user), string(payload), "application/json")
	if err != nil {
		return res, err
	}
	reader := csv.NewReader(strings.NewReader(string(data)))
	reader.FieldsPerRecord = -1
	lines, err := reader.ReadAll()
	if err != nil {
		return res, err
	}
	var docs []map[string]any
	var list []string
	var fields []string
	for _, line := range lines {
		if len(line) < 2 {
			continue
		}
		if line[1] == "error" {
			return res, errors.New(string(data))
		}
		if line[1] == "result" || fields == nil {
			fields = line
			continue
		}
		if q.Action == "objects" {
			for i, key := range fields {
				if key == "_value" && i < len(line) {
					list = append(list, line[i])
				}
			}
			continue
		}
		doc := make(map[string]any)
		for i, value := range line[:min(len(line), len(fields))] {
			if fields[i] != "" {
				doc[fields[i]] = value
			}
		}
		docs = append(docs, doc)
	}
	if q.Action == "objects" {
		return names(q, list), nil
	}
	return documents(docs), nil
}

var influxRead = regexp.MustCompile("(?i)^(SELECT|SHOW|EXPLAIN)\\b")
var influxInto = regexp.MustCompile("(?i)\\bINTO\\b")

func (h *httpAdapter) influxQL(ctx context.Context, q p.DBRequest, ro bool) (p.DBResponse, error) {
	var res p.DBResponse
	sql := strings.TrimSuffix(strings.TrimSpace(q.SQL), ";")
	read := influxRead.MatchString(sql) && !influxInto.MatchString(sql)
	if strings.Contains(sql, ";") {
		return res, errors.New("一次只能执行一条 InfluxQL 语句")
	}
	method, path, body := "GET", "/query", ""
	values := url.Values{"q": {sql}}
	if q.Catalog != "" {
		values.Set("db", q.Catalog)
	}
	if read {
		path += "?" + values.Encode()
	} else {
		if ro {
			return res, readOnlyError
		}
		method, body = "POST", values.Encode()
	}
	data, _, err := h.request(ctx, method, path, body, "application/x-www-form-urlencoded")
	if err != nil {
		return res, err
	}
	var result struct {
		Error   string
		Results []struct {
			Error  string
			Series []struct {
				Name    string
				Tags    map[string]string
				Columns []string
				Values  [][]any
			}
		}
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	if err := dec.Decode(&result); err != nil {
		return res, err
	}
	if result.Error != "" {
		return res, errors.New(result.Error)
	}
	for _, r := range result.Results {
		if r.Error != "" {
			return res, errors.New(r.Error)
		}
		if q.Action == "catalogs" || q.Action == "objects" {
			// Apply the name filter and offset before the query result row cap.
			var list []string
			for _, s := range r.Series {
				for i, col := range s.Columns {
					if col != "name" {
						continue
					}
					for _, row := range s.Values {
						if i < len(row) {
							if name, ok := row[i].(string); ok {
								list = append(list, name)
							}
						}
					}
				}
			}
			return names(q, list), nil
		}
		if len(r.Series) == 1 {
			return table(r.Series[0].Columns, r.Series[0].Values), nil
		}
		var docs []map[string]any
		for _, s := range r.Series {
			for _, row := range s.Values {
				d := map[string]any{"_measurement": s.Name, "_tags": s.Tags}
				for i, v := range row[:min(len(row), len(s.Columns))] {
					d[s.Columns[i]] = v
				}
				docs = append(docs, d)
			}
		}
		if len(docs) > 0 {
			return documents(docs), nil
		}
	}
	return p.DBResponse{Affected: -1}, nil
}
