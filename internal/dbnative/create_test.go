package dbnative

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

func TestElasticIndexAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		response           string
		confirmed, pending bool
	}{
		{`{"acknowledged":true,"shards_acknowledged":true}`, true, false},
		{`{"acknowledged":true,"shards_acknowledged":false}`, true, true},
		{`{"acknowledged":false}`, false, false},
		{`{"index":"books"}`, false, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			body, _ := io.ReadAll(req.Body)
			if req.Method != "PUT" || req.URL.Path != "/books" || string(body) != "{}" {
				t.Errorf("unexpected request %s %s %s", req.Method, req.URL.Path, body)
			}
			io.WriteString(w, tc.response)
		}))
		client := newHTTP(strings.TrimPrefix(server.URL, "http://"), agentwire.DatabaseEndpoint{Engine: "elasticsearch"}, nil)
		q := p.DBRequest{Action: "query", SQL: "PUT /books\n{}"}
		if _, err := client.run(t.Context(), q, true); !errors.Is(err, readOnlyError) {
			t.Error("read-only index creation allowed", err)
		}
		result, err := client.run(t.Context(), q, false)
		client.close()
		server.Close()
		if tc.confirmed {
			if err != nil || len(result.Rows) != 1 || (result.Message != "") != tc.pending {
				t.Errorf("wrong readiness for %s: %+v %v", tc.response, result, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "未确认") {
			t.Error("missing acknowledgement treated as success", tc.response, err)
		}
	}
}

func TestMongoCreateGuards(t *testing.T) {
	client := &mongoAdapter{database: "default"}
	q := p.DBRequest{Action: "query", SQL: `{"create":"books","$db":"selected"}`}
	if _, err := client.run(t.Context(), q, true); !errors.Is(err, readOnlyError) {
		t.Error("read-only collection creation allowed", err)
	}
	for _, sql := range []string{
		`{"$db":"other","create":"books"}`, `{"create":"books","$db":" "}`,
		`{"create":"books","$db":1}`, `{"create":"books","$db":"a","$db":"b"}`,
	} {
		q.SQL = sql
		if _, err := client.run(t.Context(), q, false); err == nil || !strings.Contains(err.Error(), "$db") {
			t.Errorf("ambiguous database for %s: %v", sql, err)
		}
	}
}

func TestMongoCommandAcknowledgement(t *testing.T) {
	write := mongo.WriteException{WriteConcernError: &mongo.WriteConcernError{Code: 64, Message: "write concern timeout"}}
	for _, tc := range []struct {
		doc          bson.M
		err          error
		acknowledged bool
	}{
		{bson.M{"ok": 1}, write, true},
		{bson.M{"ok": 1, "writeConcernError": bson.M{"code": 64}}, nil, true},
		{bson.M{"ok": 1}, nil, false},
	} {
		result := mongo.NewSingleResultFromDocument(tc.doc, tc.err, nil)
		result.Acknowledged = tc.acknowledged
		if _, err := mongoCommandReply(result); err == nil || !strings.Contains(err.Error(), "未确认") {
			t.Errorf("unconfirmed write treated as success: %v", err)
		}
	}
}
