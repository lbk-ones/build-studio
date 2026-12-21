package agentruntime

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"build-studio/internal/agentwire"
)

// 新握手取最新快照，已有连接和任务不随证书续期重建。
type liveCertificates struct {
	config   Config
	filename string
	server   atomic.Pointer[tls.Certificate]
	mu       sync.Mutex
	current  *tls.Config
	pins     map[string]string
	last     os.FileInfo
}

func (r *Runtime) liveCertificates(pair tls.Certificate) *liveCertificates {
	filename := r.config.ConfigPath
	if filename == "" {
		filename = filepath.Join(r.root, "agent.json")
	}
	live := &liveCertificates{config: r.config, filename: filename, pins: r.config.ControllerCertificates}
	live.server.Store(&pair)
	live.install(r.tlsConfig.Clone(), live.pins)
	return live
}

func (l *liveCertificates) install(trust *tls.Config, pins map[string]string) {
	trust.GetCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return l.server.Load(), nil }
	trust.SessionTicketsDisabled = true
	l.current, l.pins = trust, pins
}

func (l *liveCertificates) listener() *tls.Config {
	listener := l.current.Clone()
	listener.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.reload()
		return l.current, nil
	}
	return listener
}

// SSH 允许待登记身份加入，以及已过期身份使用原密钥恢复。支持回退本次修改。
func (l *liveCertificates) reload() {
	info, err := os.Lstat(l.filename)
	if err != nil || !info.Mode().IsRegular() || info.Size() > ConfigLimit {
		return
	}
	if l.last != nil && os.SameFile(l.last, info) && l.last.ModTime().Equal(info.ModTime()) && l.last.Size() == info.Size() {
		return
	}
	data, err := readConfigFile(l.filename, info)
	if err != nil {
		return
	}
	defer clear(data)
	l.last = info
	var next Config
	if json.Unmarshal(data, &next) != nil || !l.sameControllers(next) {
		return
	}
	for id := range l.config.ControllerCertificates {
		if next.ControllerCertificates[id] == "" {
			return
		}
	}
	for id, pem := range l.pins {
		if candidate, ok := next.ControllerCertificates[id]; ok && candidate != pem {
			old, err := agentwire.ControllerBinding(id, pem)
			renewed, parseErr := agentwire.ControllerBinding(id, candidate)
			if err != nil || parseErr != nil {
				return
			}
			if time.Now().After(old.NotAfter) && agentwire.ValidRenewal(old, renewed, x509.ExtKeyUsageClientAuth) {
				continue
			}
			if time.Now().After(renewed.NotAfter) && agentwire.ValidRenewal(renewed, old, x509.ExtKeyUsageClientAuth) {
				continue
			}
			return
		}
	}
	cfg := l.config
	cfg.ControllerCertificates = next.ControllerCertificates
	cfg.PendingControllerIDs = next.PendingControllerIDs
	if trust, err := cfg.serverTLS(); err == nil {
		l.install(trust, cfg.ControllerCertificates)
	}
}

func (l *liveCertificates) sameControllers(next Config) bool {
	return next.AgentID == l.config.AgentID && maps.Equal(next.Controllers, l.config.Controllers)
}

func readConfigFile(filename string, expected os.FileInfo) ([]byte, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(expected, info) {
		return nil, errors.New("agent.json changed during enrollment")
	}
	data, err := io.ReadAll(io.LimitReader(file, ConfigLimit+1))
	if err != nil || len(data) > ConfigLimit || int64(len(data)) != expected.Size() {
		clear(data)
		return nil, errors.New("incomplete agent.json")
	}
	return data, nil
}

// 通过已有 mTLS 与口令验证后，控制端只能续期自己的同密钥证书。
func (l *liveCertificates) renewClient(w http.ResponseWriter, req *http.Request) {
	current := req.TLS.PeerCertificates[0]
	id := current.Subject.CommonName
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 16<<10))
	if err != nil {
		http.Error(w, "invalid certificate", http.StatusBadRequest)
		return
	}
	next, err := agentwire.ParseControllerCertificate(id, string(body))
	if err != nil || time.Now().After(current.NotAfter) || time.Until(current.NotAfter) > agentwire.RenewalWindow+5*time.Minute ||
		!agentwire.ValidRenewal(current, next, x509.ExtKeyUsageClientAuth) {
		http.Error(w, "invalid renewal", http.StatusForbidden)
		return
	}
	if err := l.replacePin(current, next); err != nil {
		log.Printf("Agent certificate renewal for %s: %v", id, err)
		http.Error(w, "cannot update certificate binding", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (l *liveCertificates) replacePin(old, next *x509.Certificate) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	// 与 SSH 更新、在线登记共用安装目录的维护锁，防止跨进程覆盖配置。
	lock := filepath.Join(filepath.Dir(l.filename), ".buildstudio-update")
	if err := os.Mkdir(lock, 0700); err != nil {
		return err
	}
	defer os.Remove(lock)
	l.reload()
	info, err := os.Lstat(l.filename)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("agent.json is not a regular file")
	}
	data, err := readConfigFile(l.filename, info)
	if err != nil {
		return err
	}
	defer clear(data)
	var cfg Config
	id := old.Subject.CommonName
	bound, err := agentwire.ParseControllerCertificate(id, l.pins[id])
	if err != nil || !bound.Equal(old) || json.Unmarshal(data, &cfg) != nil || !l.sameControllers(cfg) || !maps.Equal(l.pins, cfg.ControllerCertificates) {
		return errors.New("controller binding changed")
	}
	cfg.ControllerCertificates[id] = agentwire.CertificatePEM(next)
	trust, err := cfg.serverTLS()
	if err != nil {
		return err
	}
	updated, err := cfg.MergeCertificates(data)
	if err != nil {
		return err
	}
	defer clear(updated)
	check, err := readConfigFile(l.filename, info)
	defer clear(check)
	if err != nil || !bytes.Equal(check, data) {
		return errors.New("agent.json changed during renewal")
	}
	if err := agentwire.AtomicWrite(l.filename, updated); err != nil {
		return err
	}
	l.install(trust, cfg.ControllerCertificates)
	l.last = nil
	return nil
}

func (l *liveCertificates) renewServer() error {
	pair := l.server.Load()
	if len(pair.Certificate) != 1 || pair.Leaf == nil || time.Until(pair.Leaf.NotAfter) > agentwire.RenewalWindow ||
		!agentwire.Renewable(pair.Leaf, x509.ExtKeyUsageServerAuth) {
		return nil
	}
	next, err := agentwire.RenewCertificate(*pair, x509.ExtKeyUsageServerAuth)
	if err != nil {
		return err
	}
	name := l.config.TLSCertFile
	info, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return errors.New("unsupported server certificate file")
	}
	loaded, err := tls.LoadX509KeyPair(name, l.config.TLSKeyFile)
	if err != nil || len(loaded.Certificate) != 1 || !loaded.Leaf.Equal(pair.Leaf) {
		return errors.New("server certificate or key changed")
	}
	if err := agentwire.AtomicWrite(name, []byte(agentwire.CertificatePEM(next.Leaf))); err != nil {
		return err
	}
	l.server.Store(&next)
	return nil
}

func (l *liveCertificates) checkServer() {
	if err := l.renewServer(); err != nil {
		log.Printf("Agent server certificate renewal: %v", err)
	}
}
