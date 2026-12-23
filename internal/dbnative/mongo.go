package dbnative

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type mongoAdapter struct {
	client   *mongo.Client
	database string
}

func newMongo(addr string, e agentwire.DatabaseEndpoint, cfg *tls.Config) (adapter, error) {
	opts := options.Client().SetHosts([]string{addr}).SetDirect(true).SetMaxPoolSize(1).SetRetryWrites(false).SetServerSelectionTimeout(10 * time.Second)
	if cfg != nil {
		opts.SetTLSConfig(cfg)
	}
	if e.Database == "" {
		e.Database = "test"
	}
	if e.User != "" {
		opts.SetAuth(options.Credential{Username: e.User, Password: e.Password, AuthSource: "admin"})
	}
	client, err := mongo.Connect(opts)
	if err != nil {
		return nil, err
	}
	return &mongoAdapter{client, e.Database}, nil
}

func (m *mongoAdapter) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = m.client.Disconnect(ctx)
}

func (m *mongoAdapter) open(ctx context.Context) (p.DBResponse, error) {
	if err := m.client.Ping(ctx, nil); err != nil {
		return p.DBResponse{}, err
	}
	var info struct{ Version string }
	_ = m.client.Database("admin").RunCommand(ctx, bson.D{{Key: "buildInfo", Value: 1}}).Decode(&info)
	res := information("MongoDB", info.Version, m.database, "COLLECTION", "MONGO VIEW", "MONGO INFO")
	res.Metadata.Globals = map[string]string{"MONGO INFO": "server"}
	return res, nil
}

func (m *mongoAdapter) run(ctx context.Context, q p.DBRequest, ro bool) (p.DBResponse, error) {
	var res p.DBResponse
	if q.Catalog == "" {
		q.Catalog = m.database
	}
	switch q.Action {
	case "validate":
		return res, m.client.Ping(ctx, nil)
	case "catalogs":
		list, err := m.client.ListDatabaseNames(ctx, bson.D{})
		return names(q, list), err
	case "objects":
		if q.ObjectType == "MONGO INFO" {
			q.Catalog = ""
			return names(q, []string{"buildInfo", "hello", "serverStatus"}), nil
		}
		var kind any = bson.D{{Key: "$in", Value: bson.A{"collection", "timeseries"}}}
		if q.ObjectType == "MONGO VIEW" {
			kind = "view"
		} else if q.ObjectType != "COLLECTION" {
			return res, unsupported
		}
		filter := bson.D{{Key: "type", Value: kind}}
		opts := options.ListCollections()
		if q.Table != "" {
			// A name check only needs objects visible to the caller. Avoid
			// enumerating an entire database before creating a collection.
			filter = append(filter, bson.E{Key: "name", Value: q.Table})
			opts.SetAuthorizedCollections(true)
		}
		list, err := m.client.Database(q.Catalog).ListCollectionNames(ctx, filter, opts)
		return names(q, list), err
	}
	// Ordered BSON preserves the command name, sort order and extended JSON types.
	var cmd bson.D
	if err := bson.UnmarshalExtJSON([]byte(q.SQL), false, &cmd); err != nil || len(cmd) == 0 {
		return res, errors.New("请输入 MongoDB JSON 命令，如 {\"find\":\"books\",\"filter\":{}}")
	}
	for i, e := range cmd {
		if e.Key == "$db" {
			db, ok := e.Value.(string)
			if !ok || strings.TrimSpace(db) == "" || strings.ContainsRune(db, 0) || i == 0 {
				return res, errors.New("请在命令名之后指定 $db")
			}
			q.Catalog = db
			cmd = append(cmd[:i], cmd[i+1:]...)
			break
		}
	}
	for _, e := range cmd {
		if e.Key == "$db" {
			return res, errors.New("MongoDB 命令只能指定一次 $db")
		}
	}
	switch cmd[0].Key {
	case "find", "listIndexes", "count", "distinct", "collStats", "dbStats", "hello", "ping", "buildInfo", "serverStatus":
	case "aggregate":
		if ro {
			for _, e := range cmd {
				if e.Key != "pipeline" {
					continue
				}
				stages, ok := e.Value.(bson.A)
				if !ok {
					return res, readOnlyError
				}
				for _, stage := range stages {
					doc, ok := stage.(bson.D)
					if !ok || len(doc) != 1 || doc[0].Key == "$out" || doc[0].Key == "$merge" {
						return res, readOnlyError
					}
				}
			}
		}
	case "insert", "update", "delete", "create", "drop", "createIndexes", "dropIndexes", "findAndModify":
		if ro {
			return res, readOnlyError
		}
	default:
		return res, unsupported
	}
	db := m.client.Database(q.Catalog)
	switch cmd[0].Key {
	case "find", "aggregate", "listIndexes":
		cur, err := db.RunCommandCursor(ctx, cmd)
		if err != nil {
			return res, err
		}
		defer cur.Close(ctx)
		var docs []map[string]any
		total := 0
		for cur.Next(ctx) {
			total += len(cur.Current)
			if total > p.DatabasePayloadLimit || len(docs) >= p.DatabasePageLimit {
				res.Truncated = true
				break
			}
			d, err := mongoJSON(cur.Current)
			if err != nil {
				return res, err
			}
			docs = append(docs, d)
		}
		out := documents(docs)
		out.Truncated = res.Truncated
		return out, cur.Err()
	default:
		return mongoCommandReply(db.RunCommand(ctx, cmd))
	}
}

// RunCommand may return a write concern failure as a driver error or
// inside an otherwise successful command document. Never retry the write.
func mongoCommandReply(result *mongo.SingleResult) (p.DBResponse, error) {
	var res p.DBResponse
	raw, err := result.Raw()
	var write mongo.WriteException
	if errors.As(err, &write) && write.WriteConcernError != nil {
		return res, fmt.Errorf("MongoDB 未确认写入结果，请核对后再重试：%w", err)
	}
	if err != nil {
		return res, err
	}
	doc, err := mongoJSON(raw)
	if err != nil {
		return res, err
	}
	if doc["writeErrors"] != nil {
		return res, errors.New(raw.String())
	}
	if doc["writeConcernError"] != nil || !result.Acknowledged {
		return res, fmt.Errorf("MongoDB 未确认写入结果，请核对后再重试：%s", raw.String())
	}
	res = documents([]map[string]any{doc})
	if n, ok := doc["n"].(json.Number); ok {
		res.Affected, _ = n.Int64()
	}
	return res, nil
}

func mongoJSON(raw bson.Raw) (map[string]any, error) {
	data, err := bson.MarshalExtJSON(raw, false, false)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	err = dec.Decode(&doc)
	return doc, err
}
