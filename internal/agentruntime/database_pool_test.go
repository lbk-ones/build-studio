package agentruntime

import (
	"errors"
	"testing"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func TestPoolRoutingAndLimits(t *testing.T) {
	h := &DatabaseExecutor{ctx: t.Context(), dbSlots: make(chan struct{}, 3)}
	main := &physicalConnection{id: "main"}
	s := newDatabaseSession(h, agentwire.DatabaseEndpoint{Pool: p.DBPoolSettings{MaxConnections: 3}}, main, false)
	defer s.stop()
	read := &physicalConnection{id: "read", lane: "read:a", cursors: map[string]string{"page": "read:a"}}
	s.workers = append(s.workers, read)
	if w, _, open, err := s.pick(&p.DBRequest{Action: "query", Lane: "read:b"}); err != nil || !open || w != nil {
		t.Fatal("a new read should use a free slot before borrowing an active cursor's worker")
	}
	pin := &physicalConnection{id: "private", lane: "pin:c", tx: true}
	s.workers = append(s.workers, pin)
	if w, _, _, _ := s.pick(&p.DBRequest{Action: "query", Lane: "read:b"}); w != read {
		t.Fatal("read workers must stay reusable when the pool is full")
	}
	read.op = &poolOperation{}
	if w, _, _, _ := s.pick(&p.DBRequest{Action: "query", Lane: "read:b"}); w != main {
		t.Fatal("idle primary should be available at the node-wide limit")
	}
	main.tx = true
	if w, retire, open, _ := s.pick(&p.DBRequest{Action: "query", Lane: "read:b"}); w != nil || retire != nil || open {
		t.Fatal("busy, transactional and pinned connections cannot be borrowed or evicted")
	}
	if w, _, _, _ := s.pick(&p.DBRequest{Action: "fetch", Cursor: "page"}); w != nil {
		t.Fatal("fetch should wait on busy owner")
	}
	read.op = nil
	req := p.DBRequest{Action: "fetch", Lane: pin.lane, Cursor: "page"}
	if w, _, _, _ := s.pick(&req); w != read || req.Lane != "read:a" {
		t.Fatal("cursor routed to wrong connection")
	}
	s.remove(read, true)
	if _, _, open, err := s.pick(&req); open || !errors.Is(err, errCursor) {
		t.Fatal("dead cursor was recycled")
	}
	s.remove(pin, true)
	if _, _, open, err := s.pick(&p.DBRequest{Action: "commit", Lane: pin.lane}); open || err == nil {
		t.Fatal("lost transaction reconnected")
	}
	if _, err := s.manage(p.DBRequest{Action: "resetLane", Lane: pin.lane}); err != nil {
		t.Fatal(err)
	}
	if _, _, open, err := s.pick(&p.DBRequest{Action: "query", Lane: pin.lane}); err != nil || !open {
		t.Fatal("confirmed recovery blocked")
	}
}

func TestPoolReleaseAndRecoveryGuards(t *testing.T) {
	h := &DatabaseExecutor{ctx: t.Context(), dbSlots: make(chan struct{}, 2)}
	w := &physicalConnection{id: "worker", last: time.Now()}
	s := newDatabaseSession(h, agentwire.DatabaseEndpoint{Pool: p.DBPoolSettings{MaxConnections: 2, DisableReconnect: true}}, w, false)
	defer s.stop()
	q := p.DBRequest{Action: "closeWorker", WorkerID: w.id, LastActive: w.last.UnixMilli() - 1}
	blocked := func() {
		t.Helper()
		if _, err := s.manage(q); err == nil {
			t.Fatal("accepted stale or unsafe release")
		}
	}
	blocked()
	q.LastActive++
	w.tx = true
	blocked()
	w.tx = false
	w.cursors = map[string]string{"page": ""}
	blocked()
	clear(w.cursors)
	w.op = &poolOperation{id: "active"}
	blocked()
	if _, err := s.manage(p.DBRequest{Action: "forceOperation", OperationID: "old"}); err == nil || w.op.forced {
		t.Fatal("old stop targeted next query")
	}
	w.op = nil
	s.remove(w, true)
	for _, lane := range []string{"", "read:a", "meta"} {
		action := "query"
		if lane == "meta" {
			action = "describe"
		}
		res, err := s.run(t.Context(), p.DBRequest{Action: action, Lane: lane})
		if err == nil || !res.ResetRequired || res.TransactionLost {
			t.Fatalf("unexpected reconnect %s: %+v", lane, res)
		}
	}
}

func TestPoolSettings(t *testing.T) {
	defaults := p.DBPoolSettings{}.Effective()
	if defaults.MaxConnections != 5 || defaults.IdleMinutes != 5 || defaults.ValidationSeconds != 3 || defaults.AcquireSeconds != 10 || defaults.CancelSeconds != 10 || defaults.DisableReconnect {
		t.Fatal(defaults)
	}
	for _, v := range []p.DBPoolSettings{{MaxConnections: 13}, {IdleMinutes: -1}, {AcquireSeconds: 61}, {CancelSeconds: 61}, {ValidationSeconds: 11}} {
		if v.Validate() == nil {
			t.Fatalf("accepted out-of-range settings %+v", v)
		}
	}
}
