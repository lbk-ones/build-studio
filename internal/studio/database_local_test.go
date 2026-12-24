package studio

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"build-studio/internal/agentruntime"
	p "build-studio/pkg/agentprotocol"
)

func TestDatabaseLocalProfilesAndScripts(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	target := DatabaseProfile{Name: "on this machine", AgentID: agentruntime.LocalDatabaseID, Engine: "postgresql", DriverID: "postgresql@42.7.6", Host: "localhost", Port: 5432, Database: "demo", User: "one"}
	local, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: target, Password: "secret-for-local"})
	if err != nil || !local.HasPassword {
		t.Fatal(local, err)
	}
	if nodes, err := s.Agents(); err != nil || len(nodes) != 0 {
		t.Fatal("unexpected agent", err)
	}
	local.Pool.MaxConnections = -1
	if _, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: local}); err == nil {
		t.Fatal("invalid connection pool accepted")
	}
	// Changing pool preferences must not invalidate the endpoint-bound secret.
	local.Pool = p.DBPoolSettings{MaxConnections: 3, AcquireSeconds: 8, CancelSeconds: 15, DisableReconnect: true}
	if local, err = s.DatabaseSave(ctx, DatabaseSettings{Profile: local}); err != nil || !local.HasPassword {
		t.Fatal(err)
	}
	drivers, err := s.DatabaseDrivers(ctx, agentruntime.LocalDatabaseID)
	if err != nil || len(drivers) == 0 {
		t.Fatal("no local drivers", err)
	}
	remote, err := s.AddAgent(AgentNodeRequest{ID: p.ID(), Name: "remote", Address: "https://localhost:443", Password: "test-only", MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	moved := local
	moved.AgentID = remote.ID
	if _, err = s.DatabaseSave(ctx, DatabaseSettings{Profile: moved}); err == nil {
		t.Fatal("password followed a different connection route")
	}
	target.AgentID = remote.ID
	other, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: target})
	if err != nil {
		t.Fatal(err)
	}
	sql := "-- 私有查询\nselect 1;\nselect 2;\n"
	draft := SQLScript{ProfileID: local.ID, Name: " 每日报表 ", SQL: sql, Scope: "demo / public"}
	item, err := s.DatabaseStoreScript(ctx, draft)
	if err != nil || item.Name != "每日报表" || item.Revision == "" {
		t.Fatal(item, err)
	}
	if _, err := s.DatabaseStoreScript(ctx, draft); err == nil {
		t.Fatal("duplicate name accepted")
	}
	draft.ProfileID = other.ID
	remoteScript, err := s.DatabaseStoreScript(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DatabaseMarkScriptOpened(ctx, other.ID, item.ID, item.Revision); !errors.Is(err, errScriptChanged) {
		t.Fatal("cross-profile open", err)
	}
	if err := s.DatabaseMarkScriptOpened(ctx, other.ID, remoteScript.ID, remoteScript.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DatabaseReadScript(other.ID, item.ID); err == nil {
		t.Fatal("cross-profile read")
	}
	if err := s.DatabaseDeleteScript(ctx, other.ID, item.ID, item.Revision); err == nil {
		t.Fatal("cross-profile delete")
	}
	row, err := s.db.Model("database_script").Where("id", item.ID).One()
	if err != nil || row["secret"].String() == "" || strings.Contains(row["secret"].String(), "select 1") {
		t.Fatal("script stored in clear", err)
	}
	s.Close()
	s, err = Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := s.DatabaseProfiles()
	if err != nil || len(profiles) != 2 {
		t.Fatal("reload profiles", err)
	}
	for _, profile := range profiles {
		if profile.ID == local.ID && profile.Pool != local.Pool {
			t.Fatalf("lost saved pool settings: %+v", profile.Pool)
		}
	}
	items, err := s.DatabaseScripts(local.ID)
	if err != nil || len(items) != 1 || items[0].SQL != "" || items[0].Name != item.Name {
		t.Fatal(items, err)
	}
	got, err := s.DatabaseReadScript(local.ID, item.ID)
	if err != nil || got != item || got.SidebarAt == 0 {
		t.Fatal(got, err)
	}
	if reopened, err := s.DatabaseReadScript(other.ID, remoteScript.ID); err != nil || reopened.SidebarAt <= remoteScript.SidebarAt ||
		reopened.Revision != remoteScript.Revision || reopened.UpdatedAt != remoteScript.UpdatedAt {
		t.Fatal("opening the remote profile's script should only change its sidebar time", reopened, err)
	}
	got.SQL += "select 3;"
	got.Name = "修改后的报表"
	got.SidebarAt = 0
	updated, err := s.DatabaseStoreScript(ctx, got)
	if err != nil || updated.ID != item.ID || updated.Revision == item.Revision || updated.SidebarAt != item.SidebarAt {
		t.Fatal(updated, err)
	}
	if err := s.DatabaseMarkScriptOpened(ctx, local.ID, item.ID, item.Revision); !errors.Is(err, errScriptChanged) {
		t.Fatal("stale open", err)
	}
	if _, err = s.DatabaseStoreScript(ctx, item); !errors.Is(err, errScriptChanged) {
		t.Fatal("stale save", err)
	}
	empty, err := s.DatabaseStoreScript(ctx, SQLScript{ProfileID: local.ID, Name: "空白查询"})
	if err != nil || empty.ID == "" || empty.Revision == "" {
		t.Fatal(empty, err)
	}
	if loaded, err := s.DatabaseReadScript(local.ID, empty.ID); err != nil || loaded != empty {
		t.Fatal(loaded, err)
	}
	if empty.SidebarAt <= updated.SidebarAt {
		t.Fatal("new script should come first")
	}
	if err := s.DatabaseMarkScriptOpened(ctx, local.ID, updated.ID, updated.Revision); err != nil {
		t.Fatal(err)
	}
	if records, err := s.DatabaseScripts(local.ID); err != nil || len(records) != 2 {
		t.Fatal(records, err)
	} else {
		for _, record := range records {
			if record.SQL != "" || (record.ID == updated.ID && record.SidebarAt <= empty.SidebarAt) {
				t.Fatal("invalid script list metadata", record)
			}
		}
	}
	if err := s.DatabaseDeleteScript(ctx, local.ID, empty.ID, empty.Revision); err != nil {
		t.Fatal(err)
	}
	if err := s.DatabaseDeleteScript(ctx, local.ID, item.ID, item.Revision); !errors.Is(err, errScriptChanged) {
		t.Fatal("stale delete", err)
	}
	if err := s.DatabaseDeleteScript(ctx, local.ID, item.ID, updated.Revision); err != nil {
		t.Fatal(err)
	}
	if err := s.DatabaseRemove(other.ID); err != nil {
		t.Fatal(err)
	}
	if count, err := s.db.Model("database_script").Count(); err != nil || count != 0 {
		t.Fatal("orphan script", err)
	}
}

func TestDatabaseScriptMigration15(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: DatabaseProfile{
		AgentID: agentruntime.LocalDatabaseID, Name: "existing", Engine: "mysql", DriverID: "mysql@8.4.0", Host: "localhost", Port: 3306,
	}})
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	item, err := s.DatabaseStoreScript(ctx, SQLScript{ProfileID: profile.ID, Name: "旧脚本", SQL: "SELECT 1"})
	if err == nil {
		_, err = s.db.Exec(ctx, "ALTER TABLE database_script DROP COLUMN sidebar_at; PRAGMA user_version=14;")
	}
	s.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err = Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	item.SidebarAt = item.UpdatedAt
	if loaded, err := s.DatabaseReadScript(profile.ID, item.ID); err != nil || loaded != item {
		t.Fatal("migration did not preserve the existing script", loaded, err)
	}
}

func TestDatabaseProfileMigration14(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	node, err := s.AddAgent(AgentNodeRequest{ID: p.ID(), Name: "legacy", Address: "https://localhost:443", Password: "test-only", MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	profile, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: DatabaseProfile{AgentID: node.ID, Name: "existing", Engine: "mysql", DriverID: "mysql@8.4.0", Host: "localhost", Port: 3306}, Password: "old-pass"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DatabaseSaveNotes(ctx, profile.ID, "old notes"); err != nil {
		t.Fatal(err)
	}
	_, err = s.db.Exec(ctx, `DROP TABLE database_script;
 CREATE TABLE old_profiles(id TEXT PRIMARY KEY,agent_id TEXT NOT NULL REFERENCES agent_node(id),record TEXT NOT NULL,secret TEXT NOT NULL,notes TEXT NOT NULL DEFAULT '');
 INSERT INTO old_profiles SELECT * FROM agent_database_profile;
 DROP TABLE agent_database_profile;
 ALTER TABLE old_profiles RENAME TO agent_database_profile;
 PRAGMA user_version=13;`)
	s.Close()
	s = nil
	if err != nil {
		t.Fatal(err)
	}
	s, err = Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if notes, err := s.DatabaseNotes(profile.ID); err != nil || notes != "old notes" {
		t.Fatal("lost notes", err)
	}
	if saved, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: profile}); err != nil || !saved.HasPassword {
		t.Fatal("lost password", err)
	}
	profile.ID, profile.AgentID = "", agentruntime.LocalDatabaseID
	if _, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: profile}); err != nil {
		t.Fatal("cannot save local after upgrade", err)
	}
}

func localJDBCStudio(t *testing.T) (*Studio, string) {
	t.Helper()
	if os.Getenv("BUILD_STUDIO_DATABASE_E2E") != "1" {
		t.Skip("set BUILD_STUDIO_DATABASE_E2E=1 to run real JDBC workers")
	}
	root := t.TempDir()
	if cache := os.Getenv("BUILD_STUDIO_DATABASE_TEST_CACHE"); cache != "" {
		seedDatabaseTestDrivers(t, cache, root)
	}
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, root
}

func checkQueryTiming(t *testing.T, response p.DBResponse, remote bool) {
	t.Helper()
	m := response.Timing
	if m == nil || m.JDBC == nil || m.JDBC.Bytes <= 0 || m.WorkerUS <= 0 ||
		m.WorkerUS+m.AcquireUS+m.ValidateUS > m.ExecutorUS ||
		(remote && m.RemoteUS < m.ExecutorUS) || (!remote && m.RemoteUS != 0) {
		t.Fatalf("invalid nested timings: %+v", m)
	}
	j := m.JDBC
	if j.JavaUS < j.ExecuteUS+j.RowsUS+j.EncodeUS || m.WorkerUS < j.JavaUS+j.RequestUS+j.DecodeUS+j.CheckUS {
		t.Fatalf("invalid JDBC durations: %+v, worker %d us", j, m.WorkerUS)
	}
}

func TestDatabaseLocalSQLite(t *testing.T) {
	s, root := localJDBCStudio(t)
	ctx := t.Context()
	const name = "本地 报表.sqlite"
	profile, opened := connectTestDatabase(t, s, agentruntime.LocalDatabaseID, databaseServerSpec{
		Engine: "sqlite", DriverID: "sqlite@3.53.4.0", Database: name,
	})
	if _, err := s.DatabaseRun(ctx, opened.SessionID, p.DBRequest{Action: "query", SQL: "CREATE TABLE report AS SELECT 42 AS value"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DatabaseClose(ctx, opened.SessionID); err != nil {
		t.Fatal(err)
	}
	profile.ReadOnly = true
	profile.Database = filepath.Join(root, "database", "files", agentruntime.LocalDatabaseID, name)
	if _, err := s.DatabaseSave(ctx, DatabaseSettings{Profile: profile}); err != nil {
		t.Fatal(err)
	}
	reopened, err := s.DatabaseOpen(ctx, profile.ID)
	if err != nil || !reopened.ReadOnly {
		t.Fatal("read-only reopen", err)
	}
	res, err := s.DatabaseRun(ctx, reopened.SessionID, p.DBRequest{Action: "query", SQL: "SELECT value FROM report"})
	if err != nil || len(res.Rows) != 1 || *res.Rows[0][0] != "42" {
		t.Fatal("missing data after reopen", err)
	}
	checkQueryTiming(t, res, false)
	if _, err := s.DatabaseRun(ctx, reopened.SessionID, p.DBRequest{Action: "query", SQL: "DELETE FROM report"}); err == nil {
		t.Fatal("read-only database accepted a write")
	}
	if err := s.DatabaseClose(ctx, reopened.SessionID); err != nil {
		t.Fatal(err)
	}
}

func TestDatabaseLocalJDBC(t *testing.T) {
	s, _ := localJDBCStudio(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "本机直连.mv.db")
	profile, conn := connectTestDatabase(t, s, agentruntime.LocalDatabaseID, databaseServerSpec{Engine: "h2", Database: path, User: "sa", Password: "local-" + p.ID()})
	id := conn.SessionID
	if !s.Busy() || s.DatabaseRemove(profile.ID) == nil {
		t.Fatal("active session not reserved")
	}
	run := func(action, sql string) p.DBResponse {
		res, err := s.DatabaseRun(ctx, id, p.DBRequest{Action: action, SQL: sql})
		if err != nil {
			t.Fatal(action, err)
		}
		return res
	}
	run("query", "CREATE TABLE sample (id INT PRIMARY KEY,label VARCHAR(128))")
	run("query", "INSERT INTO sample VALUES(0,'base')")
	checkQueryTiming(t, run("query", "SELECT * FROM sample"), false)
	run("begin", "")
	run("query", "INSERT INTO sample VALUES(1,'rollback')")
	run("rollback", "")
	if *run("query", "SELECT count(*) FROM sample").Rows[0][0] != "1" {
		t.Fatal("rollback failed")
	}
	verifyFileRoundTrip(t, s, id)
	running := make(chan error, 1)
	go func() {
		_, err := s.DatabaseRun(ctx, id, p.DBRequest{Action: "query", SQL: "SELECT SUM(SIN(X)) FROM SYSTEM_RANGE(1,1000000000)"})
		running <- err
	}()
	wait, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	waitAgent(t, wait, func() bool {
		s.agents.mu.Lock()
		defer s.agents.mu.Unlock()
		_, _, h := s.agents.findDatabase(id)
		return h != nil && len(h.active) != 0
	})
	if err := s.DatabaseCancel(id); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-running:
		if err == nil {
			t.Fatal("cancel failed")
		}
	case <-wait.Done():
		t.Fatal("cancel timed out")
	}
	if *run("query", "SELECT 42").Rows[0][0] != "42" {
		t.Fatal("unusable after cancel")
	}
	if err := s.DatabaseClose(ctx, id); err != nil || s.Busy() {
		t.Fatal("session leak", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if list, err := s.Agents(); err != nil || len(list) != 0 {
		t.Fatal("local connection created an Agent")
	}
}
