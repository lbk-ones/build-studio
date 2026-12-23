package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"build-studio/internal/dbdrivers"
	"build-studio/internal/dbfile"
	p "build-studio/pkg/agentprotocol"
)

type DatabaseExport struct {
	Lane      string         `json:"lane,omitempty"`
	WorkerID  string         `json:"workerId,omitempty"`
	SessionID string         `json:"sessionId"`
	SQL       string         `json:"sql"`
	Name      string         `json:"name"`
	Options   dbfile.Options `json:"options"`
	Columns   []string       `json:"columns"`
	Rows      [][]*string    `json:"rows"`
	Truncated bool           `json:"truncated"`
}

type DatabaseImport struct {
	Token     string     `json:"token"`
	SessionID string     `json:"sessionId"`
	Mode      string     `json:"mode"`
	Table     p.DBObject `json:"table"`
	Mapping   []string   `json:"mapping"`
	BatchSize int        `json:"batchSize"`
}

type DatabasePreview struct {
	Name    string         `json:"name"`
	Token   string         `json:"token"`
	Size    int64          `json:"size"`
	Columns []string       `json:"columns"`
	Rows    [][]*string    `json:"rows"`
	Options dbfile.Options `json:"options"`
}

type DatabaseFileProgress struct {
	SessionID     string `json:"sessionId"`
	Rows          int64  `json:"rows"`
	Protected     int64  `json:"protected"`
	ElapsedMS     int64  `json:"elapsedMs"`
	InTransaction bool   `json:"inTransaction"`
	Status        string `json:"status,omitempty"`
	Message       string `json:"message,omitempty"`
	Outcome       string `json:"outcome,omitempty"`
}

// A preview grants access only to the exact selected file and format. The
// path and its identity are retained by the desktop, never by the webview.
type DatabaseSource struct {
	path    string
	stat    os.FileInfo
	options dbfile.Options
}

func PreviewDatabaseFile(path string, opt dbfile.Options) (*DatabaseSource, DatabasePreview, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, DatabasePreview{}, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		return nil, DatabasePreview{}, errors.New("请选择普通数据文件")
	}
	reader, err := dbfile.NewReader(f, opt)
	if err != nil {
		return nil, DatabasePreview{}, err
	}
	view := DatabasePreview{Name: stat.Name(), Token: p.ID(), Size: stat.Size(), Columns: reader.Columns, Options: opt}
	for range 8 {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, DatabasePreview{}, err
		}
		for i, v := range row {
			if v != nil && len(*v) > 256 {
				short := strings.ToValidUTF8((*v)[:256], "") + "…"
				row[i] = &short
			}
		}
		view.Rows = append(view.Rows, row)
	}
	if len(view.Rows) == 0 {
		return nil, DatabasePreview{}, errors.New("文件中没有可导入的数据行")
	}
	return &DatabaseSource{path, stat, opt}, view, nil
}

type databaseTransferKey struct{}
type databaseTransfer struct {
	cancel      context.CancelFunc
	link        context.Context
	session     *databaseHandle
	studio      *Studio
	stop        func() bool
	progress    DatabaseFileProgress
	start, last time.Time
	report      func(DatabaseFileProgress)
}

func (s *Studio) beginDatabaseTransfer(ctx context.Context, id string, report func(DatabaseFileProgress)) (context.Context, *databaseTransfer, error) {
	g := s.agents
	g.mu.Lock()
	defer g.mu.Unlock()
	_, link, session := g.findDatabase(id)
	if session == nil || link.ctx.Err() != nil {
		return ctx, nil, errDatabaseGone
	}
	if len(session.active) != 0 || session.transfer != nil {
		return ctx, nil, errors.New("当前数据库会话正在执行其他操作")
	}
	child, cancel := context.WithCancel(ctx)
	t := &databaseTransfer{studio: s, cancel: cancel, link: link.ctx, stop: context.AfterFunc(link.ctx, cancel), session: session, report: report, start: time.Now()}
	t.progress.SessionID = id
	session.transfer = t
	return context.WithValue(child, databaseTransferKey{}, t), t, nil
}

func (t *databaseTransfer) finish() {
	t.stop()
	t.cancel()
	t.studio.agents.mu.Lock()
	t.session.transfer = nil
	t.studio.agents.mu.Unlock()
}

func (t *databaseTransfer) update(rows int, final bool) DatabaseFileProgress {
	t.progress.Rows += int64(rows)
	t.progress.ElapsedMS = time.Since(t.start).Milliseconds()
	if t.report != nil && (final || time.Since(t.last) > 150*time.Millisecond) {
		t.last = time.Now()
		t.report(t.progress)
	}
	return t.progress
}

func (s *Studio) DatabaseStopTransfer(id string) {
	s.agents.mu.Lock()
	defer s.agents.mu.Unlock()
	_, _, session := s.agents.findDatabase(id)
	if session != nil && session.transfer != nil {
		session.transfer.cancel()
	}
}

// Export a supplied page or run an explicitly selected SELECT into a fresh
// cursor. Partial files are private to this operation until the final rename.
func (s *Studio) DatabaseExport(ctx context.Context, path string, req DatabaseExport, report func(DatabaseFileProgress)) (DatabaseFileProgress, error) {
	var empty DatabaseFileProgress
	if req.Truncated && req.SQL == "" {
		return empty, errors.New("当前页含截断数据，请缩小查询字段或另行导出大字段")
	}
	if req.SQL != "" {
		sql := strings.TrimSpace(req.SQL)
		if len(req.Rows) > 0 || len(sql) < 8 || !strings.EqualFold(sql[:6], "SELECT") || !strings.ContainsRune(" \t\r\n", rune(sql[6])) {
			return empty, errors.New("全量导出仅支持显式选择的 SELECT 查询")
		}
	}
	ctx, t, err := s.beginDatabaseTransfer(ctx, req.SessionID, report)
	if err != nil {
		return empty, err
	}
	defer t.finish()
	file, err := os.CreateTemp(filepath.Dir(path), ".database-export-*")
	if err != nil {
		return empty, err
	}
	temp := file.Name()
	defer func() { _ = file.Close(); _ = os.Remove(temp) }()
	var page p.DBResponse
	if req.SQL != "" {
		page, err = s.DatabaseRun(ctx, req.SessionID, p.DBRequest{Action: "export", SQL: req.SQL, Lane: req.Lane, WorkerID: req.WorkerID, Limit: 1000, Timeout: 600})
		if err != nil {
			return empty, err
		}
		t.progress.InTransaction = page.InTransaction
		defer func() {
			if page.Cursor != "" {
				_, _ = s.DatabaseRun(context.WithoutCancel(ctx), req.SessionID, p.DBRequest{Action: "release", Cursor: page.Cursor, Timeout: 10})
			}
		}()
		req.Columns = make([]string, len(page.Columns))
		for i, c := range page.Columns {
			req.Columns[i] = c.Name
		}
	} else {
		page.Rows = req.Rows
	}
	w, err := dbfile.NewWriter(file, req.Columns, req.Options)
	if err != nil {
		return empty, err
	}
	for {
		if page.Truncated {
			return empty, errors.New("结果中有超长字段被截断，导出已取消，原文件未变更")
		}
		for _, row := range page.Rows {
			if err = ctx.Err(); err != nil {
				return empty, err
			}
			if err = w.Write(row); err != nil {
				return empty, err
			}
		}
		t.progress.Protected = w.Protected
		t.update(len(page.Rows), false)
		if !page.More {
			break
		}
		if len(page.Rows) == 0 || page.Cursor == "" {
			return empty, errors.New("数据库返回无效分页信息")
		}
		next, err := s.DatabaseRun(ctx, req.SessionID, p.DBRequest{Action: "fetch", Cursor: page.Cursor, Limit: 1000, Timeout: 600})
		if err != nil {
			return empty, err
		}
		page = next
	}
	if err = w.Finish(); err != nil {
		return empty, err
	}
	if err = file.Sync(); err != nil {
		return empty, err
	}
	if err = file.Close(); err != nil {
		return empty, err
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	if err = os.Rename(temp, path); err != nil {
		return empty, err
	}
	return t.update(0, true), nil
}

func databaseTargetName(engine, compatibility string, table p.DBObject) (string, func(string) string) {
	namespace, start := dbdrivers.Identifiers(engine, compatibility)
	end := start
	if start == "[" {
		end = "]"
	}
	quote := func(s string) string {
		return start + strings.ReplaceAll(s, end, end+end) + end
	}
	name := quote(table.Name)
	if namespace == "catalog" {
		catalog := table.Catalog
		if catalog == "" {
			catalog = table.Schema
		}
		if catalog != "" {
			name = quote(catalog) + "." + name
		}
		// The MySQL-compatible driver uses Catalog for the database.
		// Preserve its independent parent for imports and generated rows.
		if (engine == "doris" || engine == "starrocks") && table.Schema != "" && table.Catalog != "" {
			name = quote(table.Schema) + "." + name
		}
	} else {
		if table.Schema != "" {
			name = quote(table.Schema) + "." + name
		}
		if namespace == "both" && table.Catalog != "" {
			if table.Schema == "" {
				name = "." + name
			}
			name = quote(table.Catalog) + "." + name
		}
	}
	return name, quote
}

// Only resolve metadata-dependent cases here. The JDBC worker normalizes
// sizes, nested Nullable(...) and qualifiers in the original vendor names.
func databaseImportType(engine string, col p.DBColumn) (string, bool) {
	name := strings.ToUpper(strings.TrimSpace(col.Type))
	if col.Generated || col.AutoIncrement && (engine == "dm" || engine == "iris") ||
		engine == "sqlserver" && (name == "ROWVERSION" || name == "TIMESTAMP") {
		return "", false
	}
	switch col.JDBCType {
	case -2, -3, -4, 2004: // BINARY, VARBINARY, LONGVARBINARY, BLOB
		return "BINARY", true
	case 93:
		if name == "DATE" {
			return "TIMESTAMP", true
		}
	}
	return col.Type, true
}

func databaseInsert(engine, compatibility string, req DatabaseImport, columns []p.DBColumn) (p.DBRequest, []int, error) {
	target, quote := databaseTargetName(engine, compatibility, req.Table)
	known := make(map[string]p.DBColumn, len(columns))
	for _, col := range columns {
		known[col.Name] = col
	}
	var names, types, marks []string
	var indexes []int
	for i, name := range req.Mapping {
		if name == "" {
			continue
		}
		col, ok := known[name]
		paramType, writable := databaseImportType(engine, col)
		if !ok || !writable {
			return p.DBRequest{}, nil, fmt.Errorf("目标列 %.128q 不存在、重复或为生成列", name)
		}
		delete(known, name)
		names = append(names, quote(name))
		types = append(types, paramType)
		marks = append(marks, "?")
		indexes = append(indexes, i)
	}
	if len(names) == 0 {
		return p.DBRequest{}, nil, errors.New("至少需要映射一列")
	}
	sql := "INSERT INTO " + target + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(marks, ", ") + ")"
	return p.DBRequest{Action: "batch", SQL: sql, ParamTypes: types, Timeout: 180}, indexes, nil
}

func (s *Studio) DatabaseImport(ctx context.Context, src *DatabaseSource, req DatabaseImport, report func(DatabaseFileProgress)) (result DatabaseFileProgress, err error) {
	if src == nil || req.Table.Name == "" || !strings.EqualFold(req.Table.Type, "TABLE") && !strings.EqualFold(req.Table.Type, "BASE TABLE") {
		return result, errors.New("请重新选择导入文件和可写数据表")
	}
	f, err := os.Open(src.path)
	if err != nil {
		return result, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !os.SameFile(stat, src.stat) || stat.Size() != src.stat.Size() || !stat.ModTime().Equal(src.stat.ModTime()) {
		return result, errors.New("源文件已更改，请重新预览")
	}
	reader, err := dbfile.NewReader(f, src.options)
	if err != nil {
		return result, err
	}
	if len(reader.Columns) != len(req.Mapping) {
		return result, errors.New("文件列数与映射不匹配")
	}
	ctx, t, err := s.beginDatabaseTransfer(ctx, req.SessionID, report)
	if err != nil {
		return result, err
	}
	defer t.finish()
	plan, err := t.prepareInsert(ctx, req, false)
	if err != nil {
		return result, err
	}
	if err = t.writeRows(ctx, req, plan, reader.Read); err != nil {
		return result, err
	}
	return t.update(0, true), nil
}

type databaseInsertPlan struct {
	request p.DBRequest
	columns []p.DBColumn
	indexes []int
	checks  databaseImportValidators
}

// Validate the live table and transaction before consuming any rows. The
// single-session transfer reservation is held until the final commit/rollback.
func (t *databaseTransfer) prepareInsert(ctx context.Context, req DatabaseImport, forMock bool) (plan databaseInsertPlan, err error) {
	describe, err := t.studio.DatabaseRun(ctx, req.SessionID, p.DBRequest{
		Action: "describe", Catalog: req.Table.Catalog, Schema: req.Table.Schema, Table: req.Table.Name, ObjectType: req.Table.Type,
	})
	if err != nil {
		return plan, err
	}
	t.progress.InTransaction = describe.InTransaction
	if describe.ReadOnly || describe.Truncated {
		return plan, errors.New("当前连接只读或列结构不完整，无法写入")
	}
	if forMock && t.session.engine == "h2" {
		// H2 reports UUID as BINARY. File exports use hex bytes, whereas a
		// generated UUID is canonical text for the worker's UUID binder.
		for i, col := range describe.Columns {
			if strings.EqualFold(col.Type, "UUID") {
				describe.Columns[i].JDBCType = 1111 // java.sql.Types.OTHER
			}
		}
	}
	plan.request, plan.indexes, err = databaseInsert(t.session.engine, describe.Compatibility, req, describe.Columns)
	if err != nil {
		return plan, err
	}
	plan.columns = describe.Columns
	plan.checks = databaseImportChecks(t.session.engine, describe.Columns, req.Mapping)
	direct := dbdrivers.Analytical(t.session.engine)
	switch req.Mode {
	case "current":
		if !describe.InTransaction || direct {
			return plan, errors.New("当前事务状态已变化，请刷新后重试")
		}
	case "atomic", "batch":
		if describe.InTransaction || direct || (req.Mode == "batch" && !forMock) {
			return plan, errors.New("此会话无法使用所选事务模式")
		}
	case "direct":
		if !direct || describe.InTransaction {
			return plan, errors.New("此连接请使用事务写入")
		}
	default:
		return plan, errors.New("请选择有效的写入模式")
	}
	return plan, nil
}

// Both files and mock sources stream into the same size-bounded JDBC batches.
// In batch mode the JDBC worker manages each batch independently.
func (t *databaseTransfer) writeRows(ctx context.Context, req DatabaseImport, plan databaseInsertPlan, read func() ([]*string, error)) (err error) {
	s := t.studio
	request, indexes := plan.request, plan.indexes
	if req.Mode == "atomic" {
		if _, err = s.DatabaseRun(ctx, req.SessionID, p.DBRequest{Action: "begin"}); err != nil {
			return err
		}
		t.progress.InTransaction = true
	}
	attempted, committing := false, false
	defer func() {
		if err == nil {
			return
		}
		if req.Mode == "atomic" && t.progress.InTransaction {
			_, rollback := s.DatabaseRun(context.WithoutCancel(ctx), req.SessionID, p.DBRequest{Action: "rollback"})
			if rollback != nil || committing {
				t.progress.Outcome = "unknown"
				if rollback == nil {
					t.progress.InTransaction = false
					err = fmt.Errorf("%w。无法确认提交结果，请核对数据库", err)
					return
				}
				err = fmt.Errorf("%w。无法确认回滚结果，请检查连接和数据库: %v", err, rollback)
			} else {
				t.progress.InTransaction = false
				t.progress.Outcome = "rolledBack"
				err = fmt.Errorf("%w。本次写入已回滚", err)
			}
		} else if req.Mode == "current" {
			t.progress.Outcome = "pending"
			err = fmt.Errorf("%w。已处理 %d 行，当前事务尚未提交，请核对或回滚", err, t.progress.Rows)
		} else if attempted {
			t.progress.Outcome = "partial"
			err = fmt.Errorf("%w。已处理 %d 行，失败批次也可能部分写入，请先核对再重试", err, t.progress.Rows)
		}
	}()
	if req.BatchSize <= 0 {
		req.BatchSize = 200
	}
	batchLimit := min(req.BatchSize, 500, 100000/len(indexes))
	size := 0
	flush := func() error {
		if len(request.Batch) == 0 {
			return nil
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		attempted = true
		_, e := s.DatabaseRun(ctx, req.SessionID, request)
		if e != nil {
			return fmt.Errorf("数据第 %d 至 %d 行: %w", t.progress.Rows+1, t.progress.Rows+int64(len(request.Batch)), e)
		}
		t.update(len(request.Batch), false)
		request.Batch = nil
		size = 0
		return nil
	}
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		row, readErr := read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
		if err = plan.checks.validate(row, t.progress.Rows+int64(len(request.Batch))+1); err != nil {
			return err
		}
		values := row
		if len(indexes) != len(row) {
			values = make([]*string, len(indexes))
			for i, index := range indexes {
				values[i] = row[index]
			}
		}
		data, e := json.Marshal(values)
		if e != nil {
			return e
		}
		if len(data) > 2<<20 {
			return fmt.Errorf("数据第 %d 行超过单行传输限制 2 MiB", t.progress.Rows+int64(len(request.Batch))+1)
		}
		if len(request.Batch) >= batchLimit || size+len(data) > 2<<20 {
			if err = flush(); err != nil {
				return err
			}
		}
		size += len(data) + 1
		request.Batch = append(request.Batch, values)
	}
	if err = flush(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if req.Mode == "atomic" {
		// Once the transaction is being committed, await the definitive result.
		committing = true
		if _, err = s.DatabaseRun(context.WithoutCancel(ctx), req.SessionID, p.DBRequest{Action: "commit"}); err != nil {
			return err
		}
		t.progress.InTransaction = false
	}
	t.progress.Outcome = "committed"
	if req.Mode == "current" {
		t.progress.Outcome = "pending"
	}
	return nil
}
