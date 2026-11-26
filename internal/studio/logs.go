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

type logWriter struct {
	file *os.File
	mu   sync.Mutex
	err  error
}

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

func (w *logWriter) Note(format string, args ...any) {
	_, _ = fmt.Fprintf(w, "\n[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

func (w *logWriter) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

func (w *logWriter) Sync() error {
	if err := w.Err(); err != nil {
		return err
	}
	return w.file.Sync()
}

func (w *logWriter) Close() { _ = w.file.Close() }

func (s *Studio) logPath(id string) string {
	return filepath.Join(s.root, "logs", id, "execution.log")
}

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
	return &logWriter{file: f}, nil
}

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
	return LogPage{Text: strings.ToValidUTF8(string(buf), "�"), Offset: offset + int64(len(buf)), Size: size}, nil
}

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
	_, err = io.Copy(target, source.file)
	if closeErr := target.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
