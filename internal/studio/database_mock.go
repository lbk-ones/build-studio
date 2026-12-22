package studio

import (
	"context"
	"errors"
	"fmt"
	"strings"

	p "build-studio/pkg/agentprotocol"
)

// Only the generation rules cross the desktop bridge. The Agent sees the same
// prepared INSERT and bounded parameter batches as it does for a file import.
type DatabaseMock struct {
	SessionID string               `json:"sessionId"`
	Table     p.DBObject           `json:"table"`
	Mode      string               `json:"mode"`
	Rows      int                  `json:"rows"`
	BatchSize int                  `json:"batchSize"`
	Seed      int64                `json:"seed,omitempty"`
	Confirmed bool                 `json:"confirmed"`
	Columns   []DatabaseMockColumn `json:"columns"`
}

type DatabaseMockColumn struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type DatabaseMockPreview struct {
	Columns []string    `json:"columns"`
	Rows    [][]*string `json:"rows"`
}

func (m DatabaseMock) insert() (DatabaseImport, error) {
	req := DatabaseImport{SessionID: m.SessionID, Table: m.Table, Mode: m.Mode, BatchSize: m.BatchSize}
	switch {
	case m.Table.Name == "" || (!strings.EqualFold(m.Table.Type, "TABLE") && !strings.EqualFold(m.Table.Type, "BASE TABLE")):
		return req, errors.New("请选择可写数据表")
	case m.Rows < 1 || m.Rows > 10_000_000:
		return req, errors.New("模拟数据行数须在 1 至 1000 万之间")
	case m.BatchSize < 0 || m.BatchSize > 500:
		return req, errors.New("每批最多写入 500 行")
	case m.Seed < 0 || m.Seed >= 1<<53:
		return req, errors.New("随机种子超出有效范围")
	case len(m.Columns) == 0 || len(m.Columns) > 4096:
		return req, errors.New("请选择 1 至 4096 个目标字段")
	}
	if req.BatchSize == 0 {
		req.BatchSize = 500
	}
	bytes := 0
	for _, rule := range m.Columns {
		if rule.Name == "" || len(rule.Value) > 4096 {
			return req, errors.New("字段名不能为空，单个规则参数不能超过 4096 字节")
		}
		bytes += len(rule.Value)
		if bytes > 2<<20 {
			return req, errors.New("模拟数据规则参数合计超过单行传输限制 2 MiB")
		}
		req.Mapping = append(req.Mapping, rule.Name)
	}
	return req, nil
}

func (s *Studio) DatabaseMockPreview(ctx context.Context, mock DatabaseMock) (preview DatabaseMockPreview, err error) {
	req, err := mock.insert()
	if err != nil {
		return preview, err
	}
	ctx, t, err := s.beginDatabaseTransfer(ctx, req.SessionID, nil)
	if err != nil {
		return preview, err
	}
	defer t.finish()
	plan, err := t.prepareInsert(ctx, req, true)
	if err != nil {
		return preview, err
	}
	source, err := newMockSource(t.session.engine, mock, plan.columns)
	if err != nil {
		return preview, err
	}
	preview.Columns = req.Mapping
	for i := range min(5, mock.Rows) {
		row, err := source.read()
		if err != nil {
			return preview, err
		}
		if err := plan.checks.validate(row, int64(i+1)); err != nil {
			return preview, err
		}
		preview.Rows = append(preview.Rows, row)
	}
	return preview, nil
}

func (s *Studio) DatabaseMock(ctx context.Context, mock DatabaseMock, report func(DatabaseFileProgress)) (result DatabaseFileProgress, err error) {
	var t *databaseTransfer
	result.SessionID, result.Outcome = mock.SessionID, "none"
	// Always return the outcome, even if a late cancel races a successful
	// batch. Use the same terminal status for the event and the Wails result.
	defer func() {
		if t != nil {
			result = t.progress
		}
		switch {
		case err == nil:
			result.Status = "completed"
		case errors.Is(err, context.Canceled) && t != nil && t.link.Err() != nil:
			result.Status = "failed"
			result.Message = strings.Replace(err.Error(), context.Canceled.Error(), "数据库连接中断，请核对实际写入情况", 1)
		case errors.Is(err, context.Canceled):
			result.Status = "cancelled"
			result.Message = strings.Replace(err.Error(), context.Canceled.Error(), "已取消模拟写入", 1)
		default:
			result.Status, result.Message = "failed", err.Error()
		}
		if t != nil {
			t.finish()
			t.progress = result
			result = t.update(0, true)
		}
	}()
	if !mock.Confirmed {
		return result, errors.New("请先确认目标表、行数和事务模式，再写入模拟数据")
	}
	req, err := mock.insert()
	if err != nil {
		return result, err
	}
	ctx, t, err = s.beginDatabaseTransfer(ctx, req.SessionID, report)
	if err != nil {
		return result, err
	}
	t.progress.Status, t.progress.Outcome = "running", "none"
	plan, err := t.prepareInsert(ctx, req, true)
	if err != nil {
		return result, err
	}
	source, err := newMockSource(t.session.engine, mock, plan.columns)
	if err != nil {
		return result, fmt.Errorf("模拟数据规则无效，%w", err)
	}
	return result, t.writeRows(ctx, req, plan, source.read)
}
