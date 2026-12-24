package dbnative

import (
	"errors"
	"testing"

	"build-studio/internal/agentwire"
	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
	"github.com/redis/go-redis/v9"
)

func TestRedisTopologyValidation(t *testing.T) {
	for _, options := range []map[string]string{
		{"redisMode": "ring"}, {"redisMode": "sentinel"}, {"redisMode": "standalone", "redisNodes": "db:6379"},
		{"redisMode": "cluster", "redisNodes": "host:70000"}, {"redisMode": "cluster", "redisNodes": "user@host:6379"},
		{"redisMode": "cluster", "redisMaster": "unexpected"}, {"redisMode": "cluster", "password": "secret"},
	} {
		if _, err := dbdrivers.ParseRedisOptions("0", options); err == nil {
			t.Errorf("accepted invalid topology %+v", options)
		}
	}
	if _, err := dbdrivers.ParseRedisOptions("1", map[string]string{"redisMode": "cluster"}); err == nil {
		t.Fatal("expected a DB 0 restriction")
	}
	if _, err := dbdrivers.ParseRedisOptions("1", map[string]string{"redisMode": "sentinel", "redisMaster": "main", "redisNodes": "[::1]:26379, backup:26379"}); err != nil {
		t.Fatal(err)
	}
}

func TestRedisDiscoveredAddressPolicy(t *testing.T) {
	denied := errors.New("blocked by Agent")
	check := func(host string, port int) error {
		if host == "approved" && port == 6379 {
			return nil
		}
		return denied
	}
	for _, mode := range []string{"sentinel", "cluster"} {
		opts := map[string]string{"redisMode": mode, "redisNodes": "blocked:6379"}
		if mode == "sentinel" {
			opts["redisMaster"] = "primary"
		}
		e := agentwire.DatabaseEndpoint{Options: opts}
		if _, err := newRedis("approved:6379", e, nil, check); !errors.Is(err, denied) {
			t.Fatalf("%s accepted a denied seed: %v", mode, err)
		}
		delete(opts, "redisNodes")
		client, err := newRedis("approved:6379", e, nil, check)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(client.close)
		r := client.(*redisAdapter)
		_, cluster := r.client.(*redis.ClusterClient)
		if cluster != (mode == "cluster") {
			t.Fatal("wrong single-seed client")
		}
		if _, err := r.opts.Dialer(t.Context(), "tcp", "blocked:6379"); !errors.Is(err, denied) {
			t.Fatal("discovered target was not checked", err)
		}
		if cluster {
			for _, q := range []p.DBRequest{{Action: "nativeRead", SQL: "@1 GET x"}, {Action: "objects", ObjectType: "KEY", Catalog: "1"}} {
				if _, err := r.run(t.Context(), q, true); err == nil {
					t.Fatal("accepted a nonzero cluster DB")
				}
			}
		}
	}
}
