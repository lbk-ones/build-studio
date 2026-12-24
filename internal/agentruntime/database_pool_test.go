package agentruntime

import (
	"context"
	"errors"
	"testing"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

type poolProbe struct{ closed bool }

func (w *poolProbe) Done() <-chan struct{} { return nil }
func (w *poolProbe) Abort()                {}
func (w *poolProbe) Close()                { w.closed = true }
func (w *poolProbe) Call(context.Context, p.DBRequest) (p.DBResponse, error) {
	return p.DBResponse{}, nil
}

func TestPoolColdWorkspaceRouting(t *testing.T) {
	h := &DatabaseExecutor{ctx: t.Context(), dbSlots: make(chan struct{}, 3)}
	main := newPhysical(&poolProbe{}, p.DBResponse{}, func() {})
	s := newDatabaseSession(h, agentwire.DatabaseEndpoint{Engine: "postgresql", Pool: p.DBPoolSettings{}.Effective()}, main, false)
	defer s.stop()
	for _, req := range []p.DBRequest{{Action: "tables", Lane: "meta"}, {Action: "query", Lane: "read:first", SQL: "SELECT 1"}} {
		if res, err := s.run(t.Context(), req); err != nil || res.WorkerID != main.id || res.Lane != req.Lane || !s.spare(main) || main.lane != "" {
			t.Fatalf("idle primary not reused without changing session state: %s %v", res.WorkerID, err)
		}
	}
	main.op = &poolOperation{}
	if w, _, open, _ := s.pick(&p.DBRequest{Action: "tables", Lane: "meta"}); !open || w != nil {
		t.Fatal("busy primary should not prevent parallel metadata")
	}
	main.op = nil
	if _, err := s.run(t.Context(), p.DBRequest{Action: "query", SQL: "SELECT nextval('counter')"}); err != nil || s.spare(main) {
		t.Fatal("shared SQL state must not be silently discarded", err)
	}
}

func TestPoolPressureReclaimsOldestEligibleWorker(t *testing.T) {
	h := &DatabaseExecutor{ctx: t.Context(), dbSlots: make(chan struct{}, 3), sessions: map[string]*databaseSession{}}
	var workers []*physicalConnection
	for i, lane := range []string{"", "meta", "read:b"} {
		h.dbSlots <- struct{}{}
		w := newPhysical(&poolProbe{}, p.DBResponse{}, func() { <-h.dbSlots })
		w.lane, w.last = lane, time.Unix(int64(i), 0)
		s := newDatabaseSession(h, agentwire.DatabaseEndpoint{Engine: "postgresql"}, w, false)
		t.Cleanup(s.stop)
		h.sessions[w.id] = s
		workers = append(workers, w)
	}
	for _, i := range []int{1, 2, 0} {
		if err := h.reserveSlot(t.Context()); err != nil || len(h.dbSlots) != 3 {
			t.Fatal("slot budget changed", err)
		}
		if !workers[i].worker.(*poolProbe).closed || len(h.sessions[workers[i].id].workers) != 0 {
			t.Fatalf("did not reclaim expected worker %d", i)
		}
	}
	if err := h.reserveSlot(t.Context()); !errors.Is(err, errSlots) {
		t.Fatal("physical limit was not enforced", err)
	}
}

func TestPoolPressureProtectsState(t *testing.T) {
	h := &DatabaseExecutor{ctx: t.Context(), dbSlots: make(chan struct{}, 1)}
	h.dbSlots <- struct{}{}
	w := newPhysical(&poolProbe{}, p.DBResponse{}, func() { t.Fatal("protected worker released") })
	s := newDatabaseSession(h, agentwire.DatabaseEndpoint{Engine: "postgresql"}, w, false)
	defer s.stop()
	h.sessions = map[string]*databaseSession{"open": s}
	check := func() {
		t.Helper()
		if err := h.reserveSlot(t.Context()); !errors.Is(err, errSlots) || w.worker.(*poolProbe).closed {
			t.Fatal("protected connection was reclaimed", err)
		}
	}
	s.opening["read:active"] = true
	check()
	delete(s.opening, "read:active")
	w.sticky = true
	check()
	w.sticky = false
	s.endpoint.Pool.DisableReconnect = true
	check()
	s.endpoint.Pool.DisableReconnect = false
	for _, file := range []string{"h2", "sqlite", "duckdb"} {
		s.endpoint.Engine = file
		check()
	}
	s.endpoint.Engine = "postgresql"
	w.lane = "pin:script"
	check()
	for _, lane := range []string{"", "meta", "read:tab"} {
		w.lane = lane
		w.op = &poolOperation{}
		check()
		w.op = nil
		w.tx = true
		check()
		w.tx = false
		w.cursors["cursor"] = lane
		check()
		clear(w.cursors)
	}
}

func TestPoolRefusedOpenPreservesExistingConnection(t *testing.T) {
	denied := errors.New("target denied")
	h := &DatabaseExecutor{ctx: t.Context(), dbSlots: make(chan struct{}, 1),
		target:   func(agentwire.DatabaseEndpoint) (string, error) { return "", denied },
		sessions: make(map[string]*databaseSession)}
	h.dbSlots <- struct{}{}
	w := newPhysical(&poolProbe{}, p.DBResponse{}, func() { t.Fatal("existing workspace lost its slot") })
	ep := agentwire.DatabaseEndpoint{Engine: "postgresql"}
	s := newDatabaseSession(h, ep, w, false)
	defer s.stop()
	h.sessions[w.id] = s
	if _, err := h.open(t.Context(), p.ID(), ep, false); !errors.Is(err, denied) {
		t.Fatal("target policy not checked", err)
	}
	for len(h.sessions) < maxDatabaseWorkspaces {
		h.sessions[p.ID()] = &databaseSession{}
	}
	if _, err := h.open(t.Context(), p.ID(), ep, false); err == nil || errors.Is(err, denied) {
		t.Fatal("workspace limit not enforced before dialing", err)
	}
}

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

func TestDorisStreamingWorker(t *testing.T) {
	h := &DatabaseExecutor{ctx: t.Context(), dbSlots: make(chan struct{}, 3)}
	probe := &poolProbe{}
	main := newPhysical(probe, p.DBResponse{}, func() {})
	s := newDatabaseSession(h, agentwire.DatabaseEndpoint{Engine: "doris", Pool: p.DBPoolSettings{MaxConnections: 3}.Effective()}, main, false)
	defer s.stop()
	main.op = &poolOperation{}
	s.finish(main, p.DBRequest{Lane: "read:sql", Action: "pooledRead"}, p.DBResponse{Cursor: "a", More: true, Streaming: true}, nil)
	for _, lane := range []string{"read:sql", "read:other", "meta", ""} {
		if w, retire, open, err := s.pick(&p.DBRequest{Lane: lane, Action: "query"}); w != nil || retire != nil || !open || err != nil {
			t.Fatalf("lane %q reused or evicted an unread stream", lane)
		}
	}
	q := p.DBRequest{Action: "fetch", Cursor: "a"}
	if w, _, _, err := s.pick(&q); w != main || err != nil || q.Lane != "read:sql" {
		t.Fatal("fetch lost the original socket")
	}
	if _, err := s.run(t.Context(), p.DBRequest{Action: "release", Cursor: "a"}); err != nil || !probe.closed || len(s.workers) != 0 {
		t.Fatal("early release of a disposable stream should abort the worker", err)
	}

	// A pinned editor must keep its connection and must not accidentally
	// send another SQL statement while a streaming response is outstanding.
	pin := newPhysical(&poolProbe{}, p.DBResponse{}, func() {})
	pin.lane = "pin:tab"
	s.workers = append(s.workers, pin)
	pin.op = &poolOperation{}
	s.finish(pin, p.DBRequest{Lane: pin.lane, Action: "query"}, p.DBResponse{Cursor: "b", More: true, Streaming: true}, nil)
	if w, _, open, err := s.pick(&p.DBRequest{Action: "query", Lane: pin.lane}); err == nil || w != nil || open {
		t.Fatal("pinned query ran over a stream")
	}
	if _, err := s.run(t.Context(), p.DBRequest{Action: "fetch", Cursor: "b"}); err != nil {
		t.Fatal(err)
	}
	if w, _, _, err := s.pick(&p.DBRequest{Action: "query", Lane: pin.lane}); err != nil || w != pin || pin.stream != "" {
		t.Fatal("pin still blocked after EOF")
	}
}
