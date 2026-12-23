package dbnative

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/redis/go-redis/v9"
)

type redisAdapter struct {
	opts   redis.Options
	client *redis.Client
}

func dbNumber(name string) (int, error) {
	if name == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(name)
	if err != nil || n < 0 || n > 65535 {
		return 0, errors.New("Redis 数据库编号无效")
	}
	return n, nil
}

func newRedis(addr string, e agentwire.DatabaseEndpoint, cfg *tls.Config) (adapter, error) {
	n, err := dbNumber(e.Database)
	if err != nil {
		return nil, err
	}
	opt := redis.Options{Addr: addr, DB: n, Username: e.User, Password: e.Password, TLSConfig: cfg, Protocol: 2, PoolSize: 1, MaxRetries: -1, ContextTimeoutEnabled: true, ReadTimeout: 15 * time.Second}
	return &redisAdapter{opts: opt, client: redis.NewClient(&opt)}, nil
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
	result.Metadata.Globals = map[string]string{"REDIS INFO": "server"}
	return result, nil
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
		if db, rest, ok := strings.Cut(strings.TrimSpace(q.SQL), " "); ok && strings.HasPrefix(db, "@") {
			q.Catalog, q.SQL = db[1:], rest
		}
	}
	if q.Catalog != "" && q.Catalog != strconv.Itoa(r.opts.DB) {
		n, err := dbNumber(q.Catalog)
		if err != nil {
			return res, err
		}
		opt := r.opts
		opt.DB = n
		c = redis.NewClient(&opt)
		defer c.Close()
	}
	if q.Action == "objects" {
		// Never use KEYS. Stop scanning as soon as the requested page is filled.
		var cursor uint64
		seen := map[string]bool{}
		for {
			keys, next, err := c.Scan(ctx, cursor, "", 256).Result()
			if err != nil {
				return res, err
			}
			for _, key := range keys {
				if !utf8.ValidString(key) || !strings.Contains(strings.ToLower(key), strings.ToLower(q.Search)) || seen[key] {
					continue
				}
				seen[key] = true
				if q.Offset > 0 {
					q.Offset--
					continue
				}
				if len(res.Objects) >= q.Limit {
					res.More = true
					break
				}
				res.Objects = append(res.Objects, p.DBObject{Catalog: q.Catalog, Type: "KEY", Name: key})
			}
			if res.More || next == 0 {
				break
			}
			cursor = next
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
