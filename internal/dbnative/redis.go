package dbnative

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"build-studio/internal/agentwire"
	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
	"github.com/redis/go-redis/v9"
)

type redisAdapter struct {
	opts   redis.UniversalOptions
	client redis.UniversalClient
}

func newRedis(addr string, e agentwire.DatabaseEndpoint, cfg *tls.Config, checkTarget func(string, int) error) (adapter, error) {
	settings, err := dbdrivers.ParseRedisOptions(e.Database, e.Options)
	if err != nil {
		return nil, err
	}
	if (e.Options["sentinelAuth"] == "true") != (e.SentinelPassword != "") ||
		len(e.SentinelPassword) > 8192 || strings.ContainsRune(e.SentinelPassword, 0) {
		return nil, errors.New("Sentinel 认证配置无效")
	}
	check := func(address string) (string, error) {
		host, port, err := dbdrivers.RedisAddress(address)
		if err != nil {
			return "", err
		}
		return host, checkTarget(host, port)
	}
	addrs := []string{addr}
	for _, node := range settings.Nodes {
		if _, err := check(node); err != nil {
			return nil, err
		}
		if !slices.Contains(addrs, node) {
			addrs = append(addrs, node)
		}
	}
	opt := redis.UniversalOptions{
		Addrs: addrs, DB: settings.DB, Username: e.User, Password: e.Password, IsClusterMode: settings.Mode == "cluster",
		MasterName: settings.Master, SentinelUsername: settings.SentinelUser, SentinelPassword: e.SentinelPassword,
		Protocol: 2, PoolSize: 1, MaxRetries: -1, ContextTimeoutEnabled: true, ReadTimeout: 15 * time.Second,
		// Recheck every actual target, including Sentinel discovery, failover
		// and MOVED/ASK redirects. TLS verifies the address being dialed.
		Dialer: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, err := check(address)
			if err != nil {
				return nil, err
			}
			dialer := &net.Dialer{Timeout: 5 * time.Second}
			if cfg == nil {
				return dialer.DialContext(ctx, "tcp", address)
			}
			local := cfg.Clone()
			local.ServerName = host
			return (&tls.Dialer{NetDialer: dialer, Config: local}).DialContext(ctx, "tcp", address)
		},
	}
	return &redisAdapter{opts: opt, client: redis.NewUniversalClient(&opt)}, nil
}

func (r *redisAdapter) close() { _ = r.client.Close() }

func (r *redisAdapter) open(ctx context.Context) (p.DBResponse, error) {
	if err := r.client.Ping(ctx).Err(); err != nil {
		return p.DBResponse{}, err
	}
	info, _ := r.client.Info(ctx, "server").Result()
	version := ""
	for line := range strings.SplitSeq(info, "\r\n") {
		if v, ok := strings.CutPrefix(line, "redis_version:"); ok {
			version = v
		}
	}
	result := information("Redis", version, strconv.Itoa(r.opts.DB), "KEY", "REDIS INFO")
	if r.opts.IsClusterMode {
		result.Metadata.Namespaces[0].Selectable = false
	}
	result.Metadata.Globals = map[string]string{"REDIS INFO": "server"}
	return result, nil
}

// A cluster SCAN or INFO sent to a random node only covers that node.
// Order primaries consistently so a page offset has the same meaning on
// subsequent reads of an unchanged cluster.
func redisPrimaries(ctx context.Context, client redis.UniversalClient) ([]*redis.Client, error) {
	if single, ok := client.(*redis.Client); ok {
		return []*redis.Client{single}, nil
	}
	var mu sync.Mutex
	var nodes []*redis.Client
	err := client.(*redis.ClusterClient).ForEachMaster(ctx, func(_ context.Context, node *redis.Client) error {
		mu.Lock()
		nodes = append(nodes, node)
		mu.Unlock()
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return nil, errors.New("Redis Cluster 未发现主节点")
	}
	slices.SortFunc(nodes, func(a, b *redis.Client) int { return strings.Compare(a.Options().Addr, b.Options().Addr) })
	return nodes, nil
}

func redisSnapshot(ctx context.Context, client redis.UniversalClient) (p.DBResponse, error) {
	nodes, err := redisPrimaries(ctx, client)
	if err != nil {
		return p.DBResponse{}, err
	}
	columns := []string{"node", "redis_version", "uptime_in_seconds", "role", "connected_clients", "blocked_clients",
		"used_memory", "maxmemory", "instantaneous_ops_per_sec", "keyspace_hits", "keyspace_misses", "evicted_keys",
		"instantaneous_input_kbps", "instantaneous_output_kbps", "connected_slaves", "keys", "expires"}
	var rows [][]any
	for _, node := range nodes {
		info, err := node.Info(ctx).Result()
		if err != nil {
			return p.DBResponse{}, err
		}
		fields := map[string]string{"node": node.Options().Addr}
		var keys, expires int64
		for line := range strings.SplitSeq(info, "\r\n") {
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			if strings.HasPrefix(k, "db") {
				var n, exp int64
				if _, err := fmt.Sscanf(v, "keys=%d,expires=%d", &n, &exp); err == nil {
					keys += n
					expires += exp
				}
			}
			fields[k] = v
		}
		fields["keys"], fields["expires"] = strconv.FormatInt(keys, 10), strconv.FormatInt(expires, 10)
		row := make([]any, len(columns))
		for i, col := range columns {
			if value, ok := fields[col]; ok {
				row[i] = value
			}
		}
		rows = append(rows, row)
	}
	return table(columns, rows), nil
}

// Accept CLI-style commands and JSON string arrays for keys containing spaces,
// quotes or line breaks. @N scopes one command without changing the session.
func redisArgs(sql string) ([]string, error) {
	sql = strings.TrimSpace(sql)
	var args []string
	if strings.HasPrefix(sql, "[") {
		if err := json.Unmarshal([]byte(sql), &args); err != nil {
			return nil, err
		}
	} else {
		for len(sql) > 0 {
			if sql[0] == '"' {
				var arg string
				d := json.NewDecoder(strings.NewReader(sql))
				if err := d.Decode(&arg); err != nil {
					return nil, err
				}
				args = append(args, arg)
				sql = sql[d.InputOffset():]
			} else if sql[0] == '\'' {
				arg, rest, ok := strings.Cut(sql[1:], "'")
				if !ok {
					return nil, errors.New("Redis 命令缺少右引号")
				}
				args = append(args, arg)
				sql = rest
			} else {
				i := strings.IndexAny(sql, " \r\n\t")
				if i < 0 {
					i = len(sql)
				}
				args = append(args, sql[:i])
				sql = sql[i:]
			}
			sql = strings.TrimSpace(sql)
		}
	}
	if len(args) == 0 {
		return nil, errors.New("请输入 Redis 命令")
	}
	return args, nil
}

func (r *redisAdapter) run(ctx context.Context, q p.DBRequest, ro bool) (p.DBResponse, error) {
	var res p.DBResponse
	c := r.client
	switch q.Action {
	case "validate":
		return res, c.Ping(ctx).Err()
	case "catalogs":
		if r.opts.IsClusterMode {
			return names(q, []string{"0"}), nil
		}
		count := 1
		if options, err := c.ConfigGet(ctx, "databases").Result(); err == nil {
			count, _ = strconv.Atoi(options["databases"])
		}
		list := []p.DBObject{}
		for i := 0; i < min(count, 65536); i++ {
			list = append(list, p.DBObject{Name: strconv.Itoa(i)})
		}
		if count <= r.opts.DB {
			list = append(list, p.DBObject{Name: strconv.Itoa(r.opts.DB)})
		}
		return objects(q, list), nil
	case "objects":
		switch q.ObjectType {
		case "REDIS INFO":
			q.Catalog = ""
			return names(q, []string{"server", "clients", "memory", "stats", "replication", "keyspace", "persistence", "cpu"}), nil
		case "KEY":
		default:
			return res, unsupported
		}
	default:
		if q.Action == "nativeRead" && q.ObjectType == "REDIS MONITOR" && q.SQL == "INFO" {
			return redisSnapshot(ctx, c)
		}
		if db, rest, ok := strings.Cut(strings.TrimSpace(q.SQL), " "); ok && strings.HasPrefix(db, "@") {
			q.Catalog, q.SQL = db[1:], rest
		}
	}
	if q.Catalog != "" && q.Catalog != strconv.Itoa(r.opts.DB) {
		settings, err := dbdrivers.ParseRedisOptions(q.Catalog, nil)
		if err != nil {
			return res, err
		}
		if r.opts.IsClusterMode {
			return res, errors.New("Redis Cluster 仅支持数据库 0")
		}
		opt := r.opts
		opt.DB = settings.DB
		c = redis.NewUniversalClient(&opt)
		defer c.Close()
	}
	if q.Action == "objects" {
		// Never use KEYS. Stop scanning as soon as the requested page is filled.
		nodes, err := redisPrimaries(ctx, c)
		if err != nil {
			return res, err
		}
		if q.Catalog == "" {
			q.Catalog = strconv.Itoa(r.opts.DB)
		}
		seen := map[string]bool{}
		needle := strings.ToLower(q.Search)
	scan:
		for _, node := range nodes {
			var cursor uint64
			for {
				keys, next, err := node.Scan(ctx, cursor, "", 256).Result()
				if err != nil {
					return res, err
				}
				for _, key := range keys {
					if !utf8.ValidString(key) || (q.Table != "" && key != q.Table) || !strings.Contains(strings.ToLower(key), needle) || seen[key] {
						continue
					}
					seen[key] = true
					if q.Offset > 0 {
						q.Offset--
						continue
					}
					if len(res.Objects) >= q.Limit {
						res.More = true
						break scan
					}
					res.Objects = append(res.Objects, p.DBObject{Catalog: q.Catalog, Type: "KEY", Name: key})
				}
				if next == 0 {
					break
				}
				cursor = next
			}
		}
		if len(res.Objects) > 0 {
			types := make([]*redis.StatusCmd, len(res.Objects))
			_, err := c.Pipelined(ctx, func(pipe redis.Pipeliner) error {
				for i, key := range res.Objects {
					types[i] = pipe.Type(ctx, key.Name)
				}
				return nil
			})
			if err == nil {
				for i, t := range types {
					res.Objects[i].Comment = t.Val()
				}
			}
		}
		return res, nil
	}
	args, err := redisArgs(q.SQL)
	if err != nil {
		return res, err
	}
	switch strings.ToUpper(args[0]) {
	case "PING", "INFO", "DBSIZE", "GET", "MGET", "GETRANGE", "STRLEN", "EXISTS", "TYPE", "TTL", "PTTL", "SCAN", "HGET", "HGETALL", "HSCAN", "HMGET", "HLEN", "HKEYS", "HVALS", "LRANGE", "LINDEX", "LLEN", "SMEMBERS", "SISMEMBER", "SSCAN", "SCARD", "ZRANGE", "ZSCORE", "ZCARD", "ZSCAN", "XRANGE", "XLEN", "TIME":
	case "SET", "MSET", "INCR", "INCRBY", "DECR", "DEL", "UNLINK", "EXPIRE", "PEXPIRE", "PERSIST", "HSET", "HDEL", "HINCRBY", "LPUSH", "RPUSH", "LPOP", "RPOP", "SADD", "SREM", "ZADD", "ZREM", "XADD", "XDEL", "RENAME":
		if ro {
			return res, readOnlyError
		}
	default:
		return res, fmt.Errorf("暂不支持此 Redis 命令")
	}
	cmd := make([]any, len(args))
	for i, arg := range args {
		cmd[i] = arg
	}
	v, err := c.Do(ctx, cmd...).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return res, err
	}
	if strings.EqualFold(args[0], "info") {
		var rows [][]any
		for line := range strings.SplitSeq(fmt.Sprint(v), "\r\n") {
			if k, value, ok := strings.Cut(line, ":"); ok {
				rows = append(rows, []any{k, value})
			}
		}
		return table([]string{"name", "value"}, rows), nil
	}
	if data, ok := v.([]any); ok {
		var rows [][]any
		if strings.EqualFold(args[0], "hgetall") {
			for i := 0; i+1 < len(data) && i < 2*(p.DatabasePageLimit+1); i += 2 {
				rows = append(rows, data[i:i+2])
			}
			return table([]string{"field", "value"}, rows), nil
		}
		for _, value := range data[:min(len(data), p.DatabasePageLimit+1)] {
			rows = append(rows, []any{value})
		}
		return table([]string{"value"}, rows), nil
	}
	return table([]string{"value"}, [][]any{{v}}), nil
}
