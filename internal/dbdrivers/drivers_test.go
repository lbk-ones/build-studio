package dbdrivers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCatalog(t *testing.T) {
	want := strings.Fields("mysql mariadb postgresql h2 sqlite oracle db2 sqlserver doris starrocks opengauss clickhouse hive iris dm kingbase gbase shenzhou vastbase oceanbase gaussdb tidb duckdb trino")
	known := map[string]bool{}
	engines := map[string]int{}
	used := map[string]bool{}
	for _, r := range builtin {
		if NativeEngine(r.Engine) {
			if r.ID != r.Engine+"@builtin" || known[r.ID] || !r.Installed || r.Size != 0 || len(r.files) != 0 || r.RequiredJava != 0 {
				t.Fatalf("invalid native protocol entry: %+v", r)
			}
			known[r.ID] = true
			continue
		}
		if r.ID != r.Engine+"@"+r.Version || known[r.ID] || !classPattern.MatchString(r.Class) ||
			!strings.HasPrefix(r.URLPrefix, "jdbc:") || r.Size == 0 || r.Installed || len(r.files) == 0 {
			t.Fatalf("invalid catalog entry: %+v", r)
		}
		known[r.ID] = true
		minimum := 17
		if r.ID == "hive@4.2.1" {
			minimum = 21
		}
		if r.RequiredJava != minimum || r.AgentJava != 0 {
			t.Errorf("%s JVM requirements: %+v", r.ID, r.Driver)
		}
		engines[r.Engine]++
		var size int64
		for _, j := range r.files {
			if !hashPattern.MatchString(j.SHA256) || j.Size <= 0 || j.Size > maxJarBytes ||
				strings.ContainsAny(j.path(), "?#:%\\") || !strings.HasSuffix(j.path(), ".jar") || strings.Contains(j.path(), "..") {
				t.Errorf("invalid pin: %+v", j)
			}
			used[j.coordinate] = true
			size += j.Size
		}
		if r.Size != size {
			t.Errorf("bad size: %s", r.ID)
		}
	}
	for _, id := range want {
		if engines[id] == 0 || (engines[id] == 1 && id != "shenzhou") {
			t.Errorf("missing choices for %s", id)
		}
	}
	var locks map[string]artifact
	if err := json.Unmarshal(lockfile, &locks); err != nil || len(locks) != len(used) {
		t.Fatalf("pins/used = %d/%d, %v", len(locks), len(used), err)
	}
	ds := Builtins()
	ds[0].ID = "untrusted"
	if Builtins()[0].ID == "untrusted" {
		t.Fatal("caller modified builtins")
	}
	msg, err := json.Marshal(Resolved{Driver: ds[0], Jars: []string{"CREDENTIAL_PATH"}})
	if err != nil || !bytes.Contains(msg, []byte(`"urlPrefix":`)) || !bytes.Contains(msg, []byte(`"id":`)) || bytes.Contains(msg, []byte("CREDENTIAL_PATH")) {
		t.Errorf("unexpected wire data: %q", msg)
	}
}

func TestPostgreSQLCatalog(t *testing.T) {
	want := []struct{ version, checker string }{
		{"42.7.15", "3.55.1"},
		{"42.5.7", "3.5.0"},
	}
	n := 0
	for _, e := range builtin {
		if e.Engine != "postgresql" {
			continue
		}
		if n >= len(want) || e.ID != "postgresql@"+want[n].version || e.Port != 5432 ||
			e.Kind != "native" || e.Class != "org.postgresql.Driver" || e.URLPrefix != "jdbc:postgresql://" {
			t.Fatalf("unexpected pgJDBC option at %d: %+v", n, e.Driver)
		}
		if len(e.files) != 2 || e.files[0].coordinate != "org.postgresql:postgresql:"+want[n].version ||
			e.files[1].coordinate != "org.checkerframework:checker-qual:"+want[n].checker {
			t.Fatalf("%s has the wrong classpath: %+v", e.ID, e.files)
		}
		n++
	}
	if n != len(want) {
		t.Fatalf("pgJDBC versions: got %d, want %d", n, len(want))
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1, Header: make(http.Header)}
}

func pin(name, data string) artifact {
	return artifact{Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data))), coordinate: "dev.test:" + name + ":1"}
}

func mockManager(t *testing.T, files ...artifact) *Manager {
	t.Helper()
	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := entry{Driver: Driver{ID: "mock@1", Version: "1", Name: "Mock"}, files: files}
	for _, a := range files {
		e.Size += a.Size
	}
	m.entries = []entry{e}
	m.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { panic("unexpected network access") })
	return m
}

func TestInstallCacheAndIntegrity(t *testing.T) {
	a, b := pin("driver", "main"), pin("dependency", "helper")
	m := mockManager(t, a, b)
	if m.List()[0].Installed {
		t.Fatal("listed missing driver as installed")
	}
	if _, err := m.Resolve(t.Context(), "mock@1"); err == nil {
		t.Fatal("resolved missing driver")
	}
	for _, id := range []string{"", "https://untrusted.invalid/test.jar", "../mock@1", "mock@1?url=...", "mock@1.jar"} {
		if _, err := m.Install(t.Context(), id, nil); err == nil {
			t.Errorf("accepted %q", id)
		}
	}
	var requests int
	m.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		switch r.URL.String() {
		case repositories[0] + a.path():
			return response("main"), nil
		case repositories[0] + b.path():
			return response("helper"), nil
		default:
			return nil, fmt.Errorf("unexpected URL: %v", r.URL)
		}
	})
	var last int64 = -1
	res, err := m.Install(t.Context(), "mock@1", func(done, total int64) {
		if done <= last || done > total || total != 10 {
			t.Errorf("unexpected progress %d -> %d/%d", last, done, total)
		}
		last = done
	})
	if err != nil || last != 10 || !res.Installed || !m.List()[0].Installed || len(res.Jars) != 2 {
		t.Fatalf("install: %+v %v", res, err)
	}
	if _, err := m.Install(t.Context(), "mock@1", nil); err != nil {
		t.Fatal(err)
	}
	again, err := m.Resolve(t.Context(), "mock@1")
	if err != nil || !reflect.DeepEqual(again, res) || requests != 2 {
		t.Fatalf("cache: %+v, %v, %d downloads", again, err, requests)
	}
	if err := os.WriteFile(res.Jars[1], []byte("damage"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Resolve(t.Context(), "mock@1"); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("tampering went undetected: %v", err)
	}
	if m.List()[0].Installed {
		t.Fatal("listed corrupt driver as installed")
	}
	if _, err := m.Install(t.Context(), "mock@1", nil); err != nil || requests != 3 {
		t.Fatalf("repair: %v %d", err, requests)
	}
	if _, err := m.Resolve(t.Context(), "mock@1"); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentDownloadsAndCancel(t *testing.T) {
	m := mockManager(t, pin("driver", "hello"))
	var count atomic.Int32
	start := make(chan struct{})
	release := make(chan struct{})
	m.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if count.Add(1) == 1 {
			close(start)
		}
		select {
		case <-release:
			return response("hello"), nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			if _, err := m.Install(t.Context(), "mock@1", nil); err != nil {
				t.Error(err)
			}
		})
	}
	<-start
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := m.Install(ctx, "mock@1", nil)
	close(release)
	group.Wait()
	if !errors.Is(err, context.DeadlineExceeded) || count.Load() != 1 {
		t.Errorf("unexpected cancel/downloads: %v %d", err, count.Load())
	}
}

func TestMirrorRetrySharesPinsAndProgress(t *testing.T) {
	const contents = "verified"
	a := pin("driver", contents)
	m := mockManager(t, a)
	var tried []string
	m.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		tried = append(tried, r.URL.String())
		if len(tried) == 1 {
			return response("tampered"), nil
		}
		return response(contents), nil
	})
	var last int64 = -1
	res, err := m.Install(t.Context(), "mock@1", func(done, total int64) {
		if total != a.Size || done <= last || done > total || (done == total && len(tried) != 2) {
			t.Errorf("unexpected retry progress %d -> %d/%d", last, done, total)
		}
		last = done
	})
	want := []string{repositories[0] + a.path(), repositories[1] + a.path()}
	if err != nil || !reflect.DeepEqual(tried, want) || last != a.Size || !res.Installed {
		t.Fatalf("retry: %v %v last=%d", err, tried, last)
	}
	got, err := os.ReadFile(res.Jars[0])
	if err != nil || string(got) != contents {
		t.Fatalf("unverified cache bytes: %q, %v", got, err)
	}
}

func TestCanceledOrInvalidCache(t *testing.T) {
	for _, path := range []string{"", "  ", "directory*wildcard", "dir" + string(os.PathListSeparator) + "other"} {
		if _, err := New(path); err == nil {
			t.Errorf("accepted invalid classpath directory %q", path)
		}
	}
	m := mockManager(t, pin("driver", "ok"))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Resolve(ctx, "mock@1"); !errors.Is(err, context.Canceled) {
		t.Errorf("resolve: %v", err)
	}
	if _, err := m.Install(ctx, "mock@1", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("install: %v", err)
	}
	bad := m.entries[0].files[0]
	bad.Size = maxJarBytes + 1
	if err := verifyStream(t.Context(), bad, strings.NewReader(""), io.Discard, nil); err == nil {
		t.Fatal("did not reject an oversized manifest entry")
	}
}

func TestRejectedDownloadsAreNeverPublished(t *testing.T) {
	for _, scenario := range []string{"large", "small", "checksum", "redirect", "wrong-length", "interrupted", "canceled"} {
		t.Run(scenario, func(t *testing.T) {
			m := mockManager(t, pin("driver", "abc"))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			m.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				out := response("abc")
				switch scenario {
				case "large":
					out = response("abcX")
				case "small":
					out = response("ab")
				case "checksum":
					out = response("cba")
				case "wrong-length":
					out.ContentLength = 20
				case "redirect":
					if r.URL.Hostname() == "bad.invalid" {
						t.Fatal("followed redirect")
					}
					out.StatusCode = 302
					out.Header.Set("Location", "https://bad.invalid/driver.jar")
				case "interrupted":
					return nil, errors.New("do not leak proxy credentials")
				case "canceled":
					cancel()
				}
				return out, nil
			})
			_, err := m.Install(ctx, "mock@1", func(done, total int64) {
				if done == total {
					t.Fatal("reported success before verification")
				}
			})
			if err == nil || strings.Contains(err.Error(), "proxy credentials") {
				t.Fatalf("unexpected error: %v", err)
			}
			files, err := os.ReadDir(m.root)
			if err != nil || len(files) != 0 {
				t.Errorf("left files in cache: %v, %v", files, err)
			}
		})
	}
}

func TestLocalManifest(t *testing.T) {
	root := t.TempDir()
	m, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	jar := filepath.Join(m.root, "vendor.jar")
	if err := os.WriteFile(jar, []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`[{"extends":"mysql@8.4.0","version":"custom.1","class":"my.vendor.Driver","jars":[{"file":"vendor.jar","sha256":"%s"}]}]`, pin("vendor", "local").SHA256)
	write := func(json string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(m.root, "local.json"), []byte(json), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(data)
	local, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	res, err := local.Resolve(t.Context(), "mysql@custom.1")
	if err != nil || res.Kind != "custom" || res.URLPrefix != "jdbc:mysql://" || res.Jars[0] != jar || res.Port != 3306 {
		t.Fatalf("local: %+v, %v", res, err)
	}
	fields := `"displayName":"兼容产品 · Connector/J","port":13306,"requiredJava":21,`
	alias := strings.Replace(data, `"class":`, fields+`"class":`, 1)
	alias = strings.Replace(alias, "custom.1", "alias.2", 1)
	write(strings.TrimSuffix(data, "]") + "," + strings.TrimPrefix(alias, "["))
	two, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	configured, err := two.Resolve(t.Context(), "mysql@alias.2")
	if err != nil || configured.Name != "兼容产品 · Connector/J" || configured.Port != 13306 ||
		configured.RequiredJava != 21 || res.RequiredJava != 17 ||
		configured.Engine != res.Engine || configured.URLPrefix != res.URLPrefix {
		t.Fatalf("alias: %+v %v", configured, err)
	}
	if original, _ := two.entry("mysql@8.4.0"); original.Name != res.Name || original.Port != res.Port {
		t.Fatalf("overrode builtin: %+v", original)
	}
	for _, bad := range []string{
		`"requiredJava":8`, `"requiredJava":"21"`,
		`"port":0`, `"port":65536`, `"port":"3306?option=1"`, `"displayName":"jdbc:mysql://host"`,
		`"displayName":"bad\nname"`, `"urlPrefix":"jdbc:h2:mem:"`, `"properties":{"ssl":false}`,
	} {
		write(strings.Replace(data, `"class":`, bad+`,"class":`, 1))
		if _, err := New(root); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	write(strings.Replace(alias, "mysql@8.4.0", "sqlite@3.55.0.0", 1))
	if _, err := New(root); err == nil {
		t.Fatal("file engine accepted a network port")
	}
	if err := os.WriteFile(jar, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := local.Install(t.Context(), res.ID, nil); err == nil {
		t.Fatal("trusted changed local JAR")
	}
	for _, tc := range [][2]string{
		{"vendor.jar", "../vendor.jar"}, {"vendor.jar", "/vendor.jar"}, {"vendor.jar", "https://bad.invalid/vendor.jar"},
		{"custom.1", "8.4.0"}, {"custom.1", "../x"}, {"my.vendor.Driver", "Driver\\;x"},
		{"mysql@8.4.0", "unknown@8.4.0"}, {`"file":`, `"url":"https://bad.invalid/","file":`},
	} {
		write(strings.Replace(data, tc[0], tc[1], 1))
		if _, err := New(root); err == nil {
			t.Errorf("accepted %q", tc[1])
		}
	}
}
