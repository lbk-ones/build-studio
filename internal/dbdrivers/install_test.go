package dbdrivers

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

func TestSilentRepository(t *testing.T) {
	const data = "standalone driver"
	file := pin("driver", data)
	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.OpenRoot(m.root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	tr := m.client.Transport.(*http.Transport).Clone()
	if tr.ResponseHeaderTimeout <= 0 || tr.ResponseHeaderTimeout >= m.client.Timeout {
		t.Fatal("missing independent response-header timeout")
	}
	tr.ResponseHeaderTimeout = 150 * time.Millisecond
	m.client.Transport = tr
	defer tr.CloseIdleConnections()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/silent" {
			<-r.Context().Done()
			return
		}
		io.WriteString(w, data)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err = m.download(ctx, dir, file, srv.URL+"/silent", func(int64) {})
	var source *sourceError
	if !errors.As(err, &source) || !source.retry || !strings.Contains(err.Error(), "超时") || ctx.Err() != nil {
		t.Fatalf("expected retryable header timeout without cancelling install: %v", err)
	}
	if err := m.download(ctx, dir, file, srv.URL+"/mirror", func(int64) {}); err != nil {
		t.Fatal(err)
	}
}

func TestInstallRetry(t *testing.T) {
	for _, tc := range []struct {
		name      string
		results   []string
		origins   []int
		wantError string
	}{
		{"timeout-and-interruption", []string{"timeout", "partial", "ok"}, []int{0, 1, 0}, ""},
		{"interrupted-mirror", []string{"digest", "partial", "ok"}, []int{0, 1, 1}, ""},
		{"only-mirror-transient", []string{"404", "408", "ok"}, []int{0, 1, 1}, ""},
		{"rate-limited-mirror", []string{"503", "429", "ok"}, []int{0, 1, 0}, ""},
		{"retry-budget", []string{"502", "timeout", "timeout"}, []int{0, 1, 0}, "超时"},
		{"retry-after", []string{"busy", "429"}, []int{0, 1}, "429"},
		{"permanent", []string{"404", "404"}, []int{0, 1}, "404"},
		{"integrity", []string{"size", "digest"}, []int{0, 1}, "SHA-256"},
		{"no-credentials", []string{"tls", "proxy"}, []int{0, 1}, "连接"},
		{"disk", []string{"disk"}, []int{0}, "缓存"},
		{"disk-after-timeout", []string{"timeout", "disk"}, []int{0, 1}, "缓存"},
		{"cancel-backoff", []string{"408", "cancel"}, []int{0, 1}, "canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := "offline retry test " + tc.name
			file := pin("driver", data)
			m := mockManager(t, file)
			synctest.Test(t, func(t *testing.T) {
				// Each unique test digest owns a channel on this fake clock.
				defer downloadLocks.Delete(file.SHA256)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				start := time.Now()
				var tried []int
				m.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if len(tried) >= len(tc.results) {
						t.Fatalf("unexpected additional request after %v", tried)
					}
					step := tc.results[len(tried)]
					origin := -1
					for i, base := range repositories {
						if req.URL.String() == base+file.path() {
							origin = i
						}
					}
					tried = append(tried, origin)
					out := response(data)
					switch step {
					case "ok":
					case "timeout":
						return nil, fmt.Errorf("proxy-secret: %w", context.DeadlineExceeded)
					case "partial":
						out.Body = io.NopCloser(io.MultiReader(strings.NewReader(data[:6]), iotest.ErrReader(io.ErrUnexpectedEOF)))
					case "proxy":
						return nil, errors.New("proxy-secret timeout")
					case "tls":
						return nil, x509.UnknownAuthorityError{}
					case "cancel":
						time.AfterFunc(retryDelay/2, cancel)
						out.StatusCode = 500
					case "disk":
						// A directory at the pinned filename makes publication fail
						// even for a privileged test process on Unix.
						if err := os.Mkdir(filepath.Join(m.root, file.filename()), 0700); err != nil {
							t.Fatal(err)
						}
					case "busy":
						out.Header.Set("Retry-After", "120")
						out.StatusCode = 503
					case "size":
						out.ContentLength = file.Size + 1
					case "digest":
						out = response(strings.Repeat("x", len(data)))
					default:
						if _, err := fmt.Sscan(step, &out.StatusCode); err != nil {
							t.Fatal(err)
						}
					}
					return out, nil
				})
				last := int64(-1)
				resolved, err := m.Install(ctx, "mock@1", func(done, total int64) {
					if done <= last || done > total || total != file.Size || done == total && len(tried) != len(tc.origins) {
						t.Fatalf("bad progress %d -> %d/%d", last, done, total)
					}
					last = done
				})
				if !reflect.DeepEqual(tried, tc.origins) {
					t.Fatalf("attempted %v, want %v", tried, tc.origins)
				}
				if tc.wantError == "" {
					if err != nil || !resolved.Installed || last != file.Size {
						t.Fatalf("install: %v (%d bytes)", err, last)
					}
				} else if err == nil || !strings.Contains(err.Error(), tc.wantError) || strings.Contains(err.Error(), "proxy-secret") || last >= file.Size {
					t.Fatalf("expected safe failure %q, got %v (%d bytes)", tc.wantError, err, last)
				}
				if tc.name == "cancel-backoff" && (!errors.Is(err, context.Canceled) || time.Since(start) != retryDelay/2) {
					t.Fatalf("cancellation took %v: %v", time.Since(start), err)
				}
				if len(tried) == 3 && time.Since(start) != retryDelay {
					t.Fatalf("unexpected retry delay %v", time.Since(start))
				}
				if parts, err := filepath.Glob(filepath.Join(m.root, "*.part")); err != nil || len(parts) != 0 {
					t.Fatalf("partial files left behind: %v %v", parts, err)
				}
			})
		})
	}
}

func TestTransferError(t *testing.T) {
	for _, cause := range []error{syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EPIPE, io.EOF, os.ErrDeadlineExceeded} {
		err := transferError(fmt.Errorf("proxy-secret: %w", cause), "download failed")
		if !err.retry || strings.Contains(err.Error(), "proxy-secret") {
			t.Errorf("unexpected classification of %v: %+v", cause, err)
		}
	}
}
