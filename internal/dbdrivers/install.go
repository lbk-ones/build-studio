package dbdrivers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
)

// The only remote origins. Both are subject to the same compiled size and digest.
var repositories = [...]string{
	"https://repo.maven.apache.org/maven2/",
	"https://maven.aliyun.com/repository/central/",
}

const maxJarBytes = 128 << 20
const retryDelay = 500 * time.Millisecond

// Only source errors can be remedied by a different mirror. Never propagate
// transport errors verbatim: a proxy URL or credentials may appear in them.
type sourceError struct {
	message string
	retry   bool
}

func (e *sourceError) Error() string { return e.message }

func transferError(err error, message string) *sourceError {
	var network net.Error
	timeout := errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) ||
		errors.Is(err, syscall.ETIMEDOUT) || errors.As(err, &network) && network.Timeout()
	interrupted := errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed)
	if runtime.GOOS == "windows" {
		// Winsock uses different numbers from syscall's POSIX compatibility constants.
		const (
			wsaConnAborted syscall.Errno = 10053
			wsaConnReset   syscall.Errno = 10054
			wsaTimedOut    syscall.Errno = 10060
		)
		timeout = timeout || errors.Is(err, wsaTimedOut)
		interrupted = interrupted || errors.Is(err, wsaConnAborted) || errors.Is(err, wsaConnReset)
	}
	if timeout {
		message += "（网络超时）"
	} else if interrupted {
		message += "（传输中断）"
	}
	return &sourceError{message: message, retry: timeout || interrupted}
}

// The Agent already holds its process lock. Synchronize by digest across
// concurrent connections, including shared dependencies of different engines.
var (
	downloadLocks sync.Map // SHA-256 -> chan struct{}, bounded by the built-in manifest
	downloadSlots = make(chan struct{}, 4)
)

func (m *Manager) installFile(ctx context.Context, dir *os.Root, file artifact, progress func(int64)) error {
	lock, _ := downloadLocks.LoadOrStore(file.SHA256, make(chan struct{}, 1))
	gate := lock.(chan struct{})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case gate <- struct{}{}:
		defer func() { <-gate }()
	}
	if m.verify(ctx, dir, file, false) == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case downloadSlots <- struct{}{}:
		defer func() { <-downloadSlots }()
	}
	// Try each repository once, then give the first transient failure one
	// additional attempt. Never repeat a bad digest, a 404 or a rate limit.
	var retry string
	var last error
	for _, repo := range repositories {
		last = m.download(ctx, dir, file, repo+file.path(), progress)
		if last == nil {
			return nil
		}
		var source *sourceError
		if !errors.As(last, &source) {
			// A local failure (e.g. disk full) won't improve on another mirror.
			retry = ""
			break
		}
		if source.retry && retry == "" {
			retry = repo
		}
	}
	if retry != "" {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retryDelay):
		}
		last = m.download(ctx, dir, file, retry+file.path(), progress)
		if last == nil {
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fmt.Errorf("无法安装 %s：%w", file.coordinate, last)
}

func (m *Manager) download(ctx context.Context, dir *os.Root, file artifact, source string, progress func(int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if file.Size <= 0 || file.Size > maxJarBytes {
		return errors.New("JAR 大小超限")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return errors.New("无效的驱动源")
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := m.client.Do(req)
	if err != nil {
		return transferError(err, "连接 Maven 仓库失败，请检查 Agent 网络和 HTTPS_PROXY 设置")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		code := resp.StatusCode
		transient := code == http.StatusRequestTimeout || code >= 500 && code < 600
		// Do not override a server's explicit backoff with our short delay.
		return &sourceError{
			message: fmt.Sprintf("Maven 仓库返回 HTTP %d", code),
			retry:   transient && resp.Header.Get("Retry-After") == "",
		}
	}
	if resp.ContentLength >= 0 && resp.ContentLength != file.Size {
		return &sourceError{message: "JAR 下载大小与目录不匹配"}
	}
	tmp := ".download-" + rand.Text() + ".part"
	out, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("无法写入 Agent 驱动缓存")
	}
	defer func() {
		_ = out.Close()
		_ = dir.Remove(tmp)
	}()
	if err := verifyStream(ctx, file, resp.Body, out, progress); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return errors.New("保存 JAR 失败，请检查 Agent 磁盘空间")
	}
	if err := out.Close(); err != nil {
		return errors.New("关闭 JAR 文件失败")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := dir.Rename(tmp, file.filename()); err != nil {
		return errors.New("更新 JAR 缓存失败，请检查文件占用和目录权限")
	}
	m.verified.Delete(file.filename())
	return nil
}

func (m *Manager) verify(ctx context.Context, dir *os.Root, file artifact, cache bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := file.filename()
	info, err := dir.Lstat(name)
	if err != nil {
		return errors.New("JDBC 驱动尚未安装")
	}
	if !info.Mode().IsRegular() || info.Size() != file.Size {
		return errors.New("JAR 文件异常，请重新安装驱动")
	}
	if cache {
		if prev, ok := m.verified.Load(name); ok {
			old := prev.(os.FileInfo)
			if old.ModTime().Equal(info.ModTime()) && os.SameFile(info, old) {
				return nil
			}
		}
	}
	f, err := dir.Open(name)
	if err != nil {
		return errors.New("无法读取 JDBC 驱动")
	}
	defer f.Close()
	if err := verifyStream(ctx, file, f, io.Discard, nil); err != nil {
		m.verified.Delete(name)
		return err
	}
	m.verified.Store(name, info)
	return nil
}

// Bound the body independently of Content-Length and support cancellation when
// reading a large local file, as well as when reading the network response.
func verifyStream(ctx context.Context, file artifact, src io.Reader, dst io.Writer, progress func(int64)) error {
	if file.Size <= 0 || file.Size > maxJarBytes {
		return errors.New("JAR 大小超限")
	}
	digest := sha256.New()
	reader := io.LimitReader(src, file.Size+1)
	buf := make([]byte, 128<<10)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := reader.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > file.Size {
				return &sourceError{message: "JAR 超过预期大小"}
			}
			if m, werr := dst.Write(buf[:n]); werr != nil || m != n {
				return errors.New("保存 JAR 失败，请检查 Agent 磁盘空间")
			}
			_, _ = digest.Write(buf[:n])
			if progress != nil {
				progress(written)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return transferError(err, "JAR 读取失败")
		}
	}
	if written != file.Size {
		return &sourceError{message: "JAR 大小与目录不匹配"}
	}
	if hex.EncodeToString(digest.Sum(nil)) != file.SHA256 {
		return &sourceError{message: "JAR SHA-256 校验失败"}
	}
	return ctx.Err()
}
