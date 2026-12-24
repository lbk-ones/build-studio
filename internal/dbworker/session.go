// Package dbworker runs one isolated, Agent-local JDBC process per connection.
// SQL, parameters and credentials travel exclusively through anonymous pipes.
package dbworker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"build-studio/internal/process"
	"build-studio/internal/queryclock"
	p "build-studio/pkg/agentprotocol"
)

// Config is constructed by the Agent from its own JDK and verified driver store.
// Java, Jars, URL and Properties must never come directly from a remote caller.
type Config struct {
	CancelGrace                                                  time.Duration
	TrustedCertificate                                           string
	Java, CacheDir, Engine, URL, Class, User, Password, Database string
	Jars                                                         []string
	ReadOnly                                                     bool
	Properties                                                   map[string]string
}

type Session struct {
	engine      string
	cancelGrace time.Duration
	in, out     *os.File
	stop        context.CancelFunc
	done        chan struct{}
	closeOnce   sync.Once
	gate        chan struct{}
	nextID      uint32 // protected by gate
}

// DriverJVMOptions returns process-local options for the selected JDBC driver.
// Flight SQL JDBC 20 shades Netty 4.2, which defaults to noUnsafe on JDK 25.
// Its Arrow memory allocator still requires the earlier Netty behavior. The
// unshaded io.netty property has no effect in the standalone Flight JAR.
func DriverJVMOptions(class string) []string {
	if !strings.HasPrefix(class, "org.apache.arrow.") {
		return nil
	}
	args := []string{"--add-opens=java.base/java.nio=ALL-UNNAMED"}
	if class == "org.apache.arrow.driver.jdbc.ArrowFlightJdbcDriver" {
		args = append(args, "-Dorg.apache.arrow.driver.jdbc.shaded.io.netty.noUnsafe=false")
	}
	return args
}

// Open uses ctx for compilation and connection only. Call Close when finished.
func Open(ctx context.Context, cfg Config) (*Session, p.DBResponse, error) {
	var empty p.DBResponse
	if err := ctx.Err(); err != nil {
		return nil, empty, err
	}
	if cfg.Engine == "" || cfg.URL == "" || cfg.Class == "" || len(cfg.Jars) == 0 || cfg.CacheDir == "" {
		return nil, empty, errors.New("缺少 JDBC 连接或驱动配置")
	}
	for _, file := range cfg.Jars {
		if !filepath.IsAbs(file) || invalidClasspath(file) || !strings.EqualFold(filepath.Ext(file), ".jar") {
			return nil, empty, errors.New("驱动必须是已验证的本地 JAR 文件")
		}
		if fi, err := os.Stat(file); err != nil || !fi.Mode().IsRegular() {
			return nil, empty, errors.New("JDBC 驱动文件不可用")
		}
	}
	root, err := filepath.Abs(cfg.CacheDir)
	if err != nil || invalidClasspath(root) {
		return nil, empty, errors.New("JDBC 缓存路径无效")
	}
	java, classes, err := prepare(ctx, cfg.Java, root)
	if err != nil {
		return nil, empty, err
	}
	payload, err := encodeOpen(cfg)
	if err != nil {
		return nil, empty, err
	}

	dir, err := os.MkdirTemp(root, "session-")
	if err != nil {
		return nil, empty, err
	}
	stdin, in, err := os.Pipe()
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, empty, err
	}
	out, stdout, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		_ = in.Close()
		_ = os.RemoveAll(dir)
		return nil, empty, err
	}

	classpath := append([]string{classes}, cfg.Jars...)
	args := []string{"-Xms8m", "-Xmx256m", "-XX:MaxDirectMemorySize=256m", "-XX:+UseSerialGC", "-XX:ActiveProcessorCount=2",
		"-Djava.awt.headless=true", "-Dfile.encoding=UTF-8", "-Djava.io.tmpdir=" + dir}
	args = append(args, DriverJVMOptions(cfg.Class)...)
	args = append(args, "-cp", strings.Join(classpath, string(os.PathListSeparator)), "AgentJdbc")
	life, stop := context.WithCancel(context.Background())
	if cfg.CancelGrace <= 0 {
		cfg.CancelGrace = 10 * time.Second
	}
	s := &Session{engine: cfg.Engine, in: in, out: out, stop: stop, done: make(chan struct{}), gate: make(chan struct{}, 1), cancelGrace: cfg.CancelGrace}
	go func() {
		_ = process.RunWithInput(life, java, dir, args, javaEnv, stdin, stdout, io.Discard)
		stop()
		_ = stdin.Close()
		_ = stdout.Close()
		_ = in.Close()
		_ = out.Close()
		_ = os.RemoveAll(dir)
		close(s.done)
	}()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	res, err := s.exchange(ctx, 0, payload, 0)
	if err != nil {
		s.Close()
		return nil, res, err
	}
	for i, level := range res.Metadata.Namespaces {
		if level.Field == "database" || (level.Kind == "DATABASE" && !level.Selectable && res.Catalog == "") {
			res.Metadata.Namespaces[i].Name = cfg.Database
		}
	}
	return s, res, nil
}

func (s *Session) Done() <-chan struct{} { return s.done }

// Abort only this physical connection. Unlike Close, it never waits for JDBC.
func (s *Session) Abort() { s.stop() }

// Close requests a rollback and closes all cursors. Kill a wedged driver tree.
func (s *Session) Close() {
	s.closeOnce.Do(func() {
		timer := time.AfterFunc(1500*time.Millisecond, s.stop)
		defer timer.Stop()
		_ = s.in.Close()
		<-s.done
	})
}

var errClosed = errors.New("数据库连接已关闭，请重新连接")

// Call serializes access to the JDBC Connection while allowing the caller to
// cancel an individual operation without canceling the session's context.
func (s *Session) Call(ctx context.Context, req p.DBRequest) (p.DBResponse, error) {
	var empty p.DBResponse
	switch req.Action {
	case "validate", "pooledRead", "query", "browse", "export", "fetch", "release", "batch", "deleteRows", "begin", "commit", "rollback",
		"catalogs", "schemas", "tables", "objects", "describe", "ddl", "explain":
	default:
		return empty, errors.New("不支持的数据库操作")
	}
	if req.Timeout <= 0 {
		req.Timeout = 30
	}
	req.Timeout = min(600, req.Timeout)
	if req.Limit <= 0 {
		switch req.Action {
		case "catalogs", "schemas", "tables", "objects":
			req.Limit = 500
		case "browse":
			req.Limit = 50
		default:
			req.Limit = 200
		}
	}
	switch req.Action {
	case "catalogs", "schemas", "tables", "objects":
		req.Limit = min(req.Limit, 2000)
	default:
		req.Limit = min(req.Limit, p.DatabasePageLimit)
	}
	if req.Offset < 0 || req.Offset > 1<<31-1 {
		return empty, errors.New("元数据偏移量无效")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(req.Timeout)*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		return empty, ctx.Err()
	case <-s.done:
		return p.DBResponse{Lost: true}, errClosed
	case s.gate <- struct{}{}:
	}
	defer func() { <-s.gate }()
	s.nextID++
	start := queryclock.Now()
	payload, err := encodeCall(s.nextID, req)
	if err != nil {
		return empty, err
	}
	grace := s.cancelGrace
	if req.Action == "validate" {
		// A health probe never runs on a transaction or a live cursor.
		grace = 0
	}
	requestUS := queryclock.Since(start).Microseconds()
	res, err := s.exchange(ctx, s.nextID, payload, grace)
	if res.Timing != nil && res.Timing.JDBC != nil {
		res.Timing.JDBC.RequestUS = requestUS
	}
	return res, err
}

func (s *Session) exchange(ctx context.Context, id uint32, payload []byte, grace time.Duration) (p.DBResponse, error) {
	var res p.DBResponse
	if err := ctx.Err(); err != nil {
		return res, err
	}
	started := queryclock.Now()
	sent := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := s.in.Write(payload)
		close(sent)
		if err == nil {
			err = readReply(s.out, id, s.engine, &res)
		}
		result <- err
	}()
	var err error
	select {
	case err = <-result:
	case <-ctx.Done():
		// Never interleave cancellation with a partially written request.
		// The watchdog covers both blocked pipe writes and stuck JNI drivers.
		watchdog := time.AfterFunc(grace, s.stop)
		<-sent
		if id == 0 {
			s.stop()
		} else {
			_, _ = s.in.Write(encodeCancel(id))
		}
		err = <-result
		if !watchdog.Stop() && err == nil {
			// The reply raced a forced abort. Keep the server's diagnostics,
			// but never advertise this connection as reusable.
			res.Lost = true
		}
		if err != nil {
			s.stop()
			if id == 0 {
				return p.DBResponse{}, ctx.Err()
			}
			return p.DBResponse{Lost: true}, fmt.Errorf("%w，驱动未及时响应，已终止当前物理连接，请确认操作结果", ctx.Err())
		}
		if res.Error != "" {
			return res, fmt.Errorf("%w: %s", ctx.Err(), res.Error)
		}
	}
	if err != nil {
		s.stop()
		return p.DBResponse{Lost: true}, fmt.Errorf("%w（请检查 JDK 17+、驱动和内存，大查询请按主键范围分批）: %v", errClosed, err)
	}
	res.ElapsedMS = queryclock.Since(started).Milliseconds()
	if res.Error != "" {
		return res, errors.New(res.Error)
	}
	return res, nil
}
