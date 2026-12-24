package dbdrivers

import (
	"errors"
	"net"
	"strconv"
	"strings"
)

// RedisOptions is checked on both sides of the Agent boundary. Only
// non-secret topology fields belong in the saved profile's options map.
type RedisOptions struct {
	Mode, Master, SentinelUser string
	Nodes                      []string
	DB                         int
}

func RedisAddress(addr string) (string, int, error) {
	host, port, err := net.SplitHostPort(addr)
	n, parseErr := strconv.Atoi(port)
	if err != nil || parseErr != nil || n < 1 || n > 65535 || host == "" || len(host) > 255 ||
		net.JoinHostPort(host, strconv.Itoa(n)) != addr || strings.ContainsAny(host, " /\\@?#,;\x00\r\n\t%[]") ||
		(strings.Contains(host, ":") && net.ParseIP(host) == nil) {
		return "", 0, errors.New("Redis 节点地址无效，请填写 主机:端口，IPv6 地址需加方括号")
	}
	return host, n, nil
}

func ParseRedisOptions(database string, options map[string]string) (RedisOptions, error) {
	o := RedisOptions{Mode: options["redisMode"], Master: options["redisMaster"], SentinelUser: options["sentinelUser"]}
	if database != "" {
		n, err := strconv.Atoi(database)
		if err != nil || n < 0 || n > 65535 {
			return o, errors.New("Redis 数据库编号无效")
		}
		o.DB = n
	}
	for k, v := range options {
		switch k {
		case "redisMode", "redisNodes":
		case "redisMaster", "sentinelUser", "sentinelAuth":
			if o.Mode != "sentinel" || len(v) > 512 || strings.ContainsAny(v, "\x00\r\n") {
				return o, errors.New("无效的 Sentinel 参数")
			}
		default:
			return o, errors.New("不支持该 Redis 连接参数")
		}
	}
	switch o.Mode {
	case "sentinel":
		if strings.TrimSpace(o.Master) == "" || strings.ContainsAny(o.Master, " \t") {
			return o, errors.New("请填写 Sentinel 监控的主节点名称")
		}
		if options["sentinelAuth"] != "true" && (o.SentinelUser != "" || options["sentinelAuth"] != "") {
			return o, errors.New("请启用 Sentinel 认证")
		}
	case "cluster":
		if o.DB != 0 {
			return o, errors.New("Redis Cluster 仅支持数据库 0")
		}
	case "", "standalone":
		if options["redisNodes"] != "" {
			return o, errors.New("单机模式不支持附加节点")
		}
	default:
		return o, errors.New("未知的 Redis 连接模式")
	}
	if nodes := options["redisNodes"]; nodes != "" {
		if len(nodes) > 8192 || strings.Count(nodes, ",") >= 31 {
			return o, errors.New("最多可指定 31 个附加节点")
		}
		for node := range strings.SplitSeq(nodes, ",") {
			addr := strings.TrimSpace(node)
			if _, _, err := RedisAddress(addr); err != nil {
				return o, err
			}
			o.Nodes = append(o.Nodes, addr)
		}
	}
	return o, nil
}
