package studio

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// logWriter 将步骤日志与进程输出写入同一个文件。互斥锁保护并发写入和首次写入错误。
type logWriter struct {
	file *os.File
	mu   sync.Mutex
	err  error
}

// Write 在持锁状态下写入一段内容。首次写入错误会保留，后续写操作可以直接返回同一错误。
func (w *logWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.file.Write(data)
	w.err = err
	return n, err
}

// Note 写入带本地时间的日志行。格式化写入的错误可由调用方随后通过 Err 或 Sync 读取。
func (w *logWriter) Note(format string, args ...any) {
	_, _ = fmt.Fprintf(w, "\n[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

// Err 返回当前已记录的写入错误，在写入成功或尚未写入时返回 nil。
func (w *logWriter) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// Sync 优先返回已记录的写入错误，否则将日志文件的缓冲内容同步到存储设备。
func (w *logWriter) Sync() error {
	if err := w.Err(); err != nil {
		return err
	}
	return w.file.Sync()
}

// Close 释放日志文件句柄。执行流程会先通过 Sync 检查日志写入是否成功。
func (w *logWriter) Close() { _ = w.file.Close() }

// logPath 根据执行 ID 拼出日志文件在应用数据目录下的路径。
func (s *Studio) logPath(id string) string {
	return filepath.Join(s.root, "logs", id, "execution.log")
}

// openLog 打开指定执行的日志。create 为 true 时创建父目录并独占创建文件，原有日志文件会触发错误。
// create 为 false 时仅读取已有日志文件。
func (s *Studio) openLog(id string, create bool) (*logWriter, error) {
	path := s.logPath(id)
	flag := os.O_RDONLY
	if create {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		flag = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	}
	f, err := os.OpenFile(path, flag, 0600)
	if err != nil {
		return nil, err
	}
	return &logWriter{
		file: f,
	}, nil
}

// ReadLog 每次最多读取 64 KiB，并返回下一次读取所需的字节偏移和当前文件大小。
// 日志尚未创建时返回空页。日志仍在写入或页后仍有内容时，末尾跨边界的 UTF-8 字符留给下次读取。
func (s *Studio) ReadLog(id string, offset int64) (LogPage, error) {
	run, err := s.Execution(id)
	if err != nil {
		return LogPage{}, err
	}
	w, err := s.openLog(run.ID, false)
	if os.IsNotExist(err) {
		return LogPage{}, nil
	}
	if err != nil {
		return LogPage{}, err
	}
	defer w.Close()
	info, err := w.file.Stat()
	if err != nil {
		return LogPage{}, err
	}
	size := info.Size()
	if run.AgentID != "" {
		committed, err := s.db.Model("agent_remote_task").Where("task_id", id).Value("log_bytes")
		if err != nil {
			return LogPage{}, err
		}
		if !committed.IsNil() {
			size = min(size, committed.Int64())
		}
	}
	offset = min(max(offset, 0), size)
	buf := make([]byte, min(size-offset, 64*1024))
	n, err := w.file.ReadAt(buf, offset)
	if err != nil && err != io.EOF {
		return LogPage{}, err
	}
	buf = buf[:n]
	if offset+int64(n) < size || Active(run.Status) {
		// The next read owns any UTF-8 character split across pages or writes.
		for i := len(buf) - 1; i >= 0 && len(buf)-i < utf8.UTFMax; i-- {
			if utf8.RuneStart(buf[i]) {
				if !utf8.FullRune(buf[i:]) {
					buf = buf[:i]
				}
				break
			}
		}
	}
	return LogPage{
		Text:   strings.ToValidUTF8(string(buf), "�"),
		Offset: offset + int64(len(buf)),
		Size:   size,
	}, nil
}

// ExportLog 将指定执行的现有日志复制到新文件。目标已存在时返回错误，复制或关闭失败时清理部分写入的文件。
func (s *Studio) ExportLog(id, path string) error {
	run, err := s.Execution(id)
	if err != nil {
		return err
	}
	source, err := s.openLog(run.ID, false)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("无法创建导出文件（请选择尚未存在的文件名）: %w", err)
	}
	var reader io.Reader = source.file
	if run.AgentID != "" {
		committed, queryErr := s.db.Model("agent_remote_task").Where("task_id", id).Value("log_bytes")
		if queryErr != nil {
			target.Close()
			_ = os.Remove(path)
			return queryErr
		}
		if !committed.IsNil() {
			reader = io.LimitReader(reader, committed.Int64())
		}
	}
	_, err = io.Copy(target, reader)
	if closeErr := target.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
