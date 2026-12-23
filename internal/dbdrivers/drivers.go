// Package dbdrivers manages the allowlisted JDBC drivers for desktop and Agent connections.
package dbdrivers

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Driver describes a single choice in the database driver picker. It does not
// include installation paths, download locations or credentials.
type Driver struct {
	ID           string   `json:"id"`
	Engine       string   `json:"engine"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Class        string   `json:"class"`
	URLPrefix    string   `json:"urlPrefix"`
	Kind         string   `json:"kind"`
	Port         int      `json:"port"`
	Installed    bool     `json:"installed"`
	Size         int64    `json:"size"`
	Detail       string   `json:"detail"`
	RequiredJava int      `json:"requiredJava,omitempty"`
	AgentJava    int      `json:"agentJava,omitempty"`
	OptionNames  []string `json:"optionNames,omitempty"`
}

// Resolved contains local, verified classpath entries, in loading order.
type Resolved struct {
	Driver
	Jars []string `json:"-"`
}

type Manager struct {
	root     string
	entries  []entry
	client   *http.Client
	verified sync.Map // SHA-256 -> os.FileInfo. Only List may reuse a previous verification.
}

// Reuse the standard proxy and TLS settings. Bound the wait for a silent
// repository separately from the transfer time of a large standalone JAR.
var repositoryTransport = func() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.ResponseHeaderTimeout = 25 * time.Second
	return tr
}()

// New takes the host's data directory. Metadata is immutable for the lifetime
// of this manager. Restart the application after changing the local manifest.
func New(root string) (*Manager, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("数据目录不能为空")
	}
	abs, err := filepath.Abs(root)
	if err != nil || strings.ContainsAny(abs, "*\r\n"+string(filepath.ListSeparator)) {
		return nil, errors.New("数据目录不能包含 Java classpath 分隔符")
	}
	dir := filepath.Join(abs, "database", "drivers")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, errors.New("无法创建数据库驱动目录")
	}
	m := &Manager{root: dir, entries: builtin[:len(builtin):len(builtin)], client: &http.Client{
		Transport:     repositoryTransport,
		Timeout:       3 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if err := m.readLocal(); err != nil {
		return nil, err
	}
	return m, nil
}

// List checks each unique artifact once, then reuses the result for unchanged
// files. Resolve always reads and hashes every JAR before use.
func (m *Manager) List() []Driver {
	list := make([]Driver, len(m.entries))
	dir, err := os.OpenRoot(m.root)
	if err == nil {
		defer dir.Close()
	}
	seen := make(map[string]bool)
	for i, e := range m.entries {
		d := e.Driver
		d.OptionNames = optionNames(d)
		d.Installed = d.Installed || err == nil
		for _, file := range e.files {
			if !d.Installed {
				break
			}
			key := file.filename() + file.SHA256
			installed, ok := seen[key]
			if !ok {
				installed = m.verify(context.Background(), dir, file, true) == nil
				seen[key] = installed
			}
			d.Installed = installed
		}
		list[i] = d
	}
	return list
}

func (m *Manager) entry(id string) (entry, bool) {
	for _, e := range m.entries {
		if e.ID == id {
			return e, true
		}
	}
	return entry{}, false
}

// Install accepts only the ID of a known driver. The callback runs on the
// caller's goroutine and receives cumulative bytes including cached files.
func (m *Manager) Install(ctx context.Context, id string, progress func(done, total int64)) (Resolved, error) {
	return m.prepare(ctx, id, true, progress)
}

// Resolve never contacts a registry. Only a complete, verified classpath may be
// handed to the JDBC worker.
func (m *Manager) Resolve(ctx context.Context, id string) (Resolved, error) {
	return m.prepare(ctx, id, false, nil)
}

func (m *Manager) prepare(ctx context.Context, id string, install bool, progress func(int64, int64)) (Resolved, error) {
	if err := ctx.Err(); err != nil {
		return Resolved{}, err
	}
	e, ok := m.entry(id)
	if !ok {
		return Resolved{}, errors.New("未知 JDBC 驱动，请刷新驱动目录")
	}
	if NativeEngine(e.Engine) {
		return Resolved{Driver: e.Driver}, nil
	}
	dir, err := os.OpenRoot(m.root)
	if err != nil {
		return Resolved{}, errors.New("无法读取数据库驱动目录")
	}
	defer dir.Close()
	resolved := Resolved{Driver: e.Driver}
	var done int64
	report := func(n int64) {
		if progress != nil && n > done {
			done = n
			progress(done, e.Size)
		}
	}
	if progress != nil {
		progress(0, e.Size)
	}
	for _, file := range e.files {
		offset := done
		err := m.verify(ctx, dir, file, false)
		if err != nil && install && file.local == "" {
			err = m.installFile(ctx, dir, file, func(n int64) {
				// Reserve the last byte for successful validation and atomic publication.
				report(offset + min(n, file.Size-1))
			})
		}
		if err != nil {
			return Resolved{}, fmt.Errorf("%s %s：%w", e.Name, e.Version, err)
		}
		report(offset + file.Size)
		resolved.Jars = append(resolved.Jars, filepath.Join(m.root, file.filename()))
	}
	resolved.Installed = true
	return resolved, nil
}
