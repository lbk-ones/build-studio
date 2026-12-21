package agentruntime

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
)

// ValidateTLS 用于维护前检查远端配置，不在控制端打开远端证书文件。
func (c Config) ValidateTLS() error {
	_, err := c.serverTLS()
	return err
}

func (c Config) serverTLS() (*tls.Config, error) {
	if c.TLSCertFile == "" || c.TLSKeyFile == "" {
		return nil, errors.New("Agent requires HTTPS: set tlsCertFile and tlsKeyFile")
	}
	ids := make([]string, 0, len(c.Controllers)+1)
	if c.AgentID != "" {
		ids = append(ids, c.AgentID)
	}
	for id := range c.Controllers {
		ids = append(ids, id)
	}
	// 迁移旧多控制端配置时，其他桌面端尚未登记证书。仅显式待登记的 ID
	// 可暂缺证书，它们不进入信任池，不能仅凭口令连接。
	pending := make(map[string]bool, len(c.PendingControllerIDs))
	for _, id := range c.PendingControllerIDs {
		_, bound := c.ControllerCertificates[id]
		_, extra := c.Controllers[id]
		if !p.ValidID(id) || pending[id] || bound || (id != c.AgentID && !extra) {
			return nil, errors.New("invalid pendingControllerIds")
		}
		pending[id] = true
	}
	if len(c.ControllerCertificates) == 0 || len(ids) != len(c.ControllerCertificates)+len(pending) {
		return nil, errors.New("controllerCertificates must contain exactly one client certificate per active controller ID")
	}
	roots := x509.NewCertPool()
	pins := make(map[string]*x509.Certificate, len(ids))
	keys := make(map[string]bool, len(ids))
	for _, id := range ids {
		if pending[id] {
			continue
		}
		if !p.ValidID(id) {
			return nil, errors.New("invalid controller ID")
		}
		cert, err := agentwire.ControllerBinding(id, c.ControllerCertificates[id])
		if err != nil {
			return nil, fmt.Errorf("controllerCertificates[%s]: %w", id, err)
		}
		key := string(cert.RawSubjectPublicKeyInfo)
		if keys[key] {
			return nil, errors.New("each controller requires a distinct client key")
		}
		keys[key] = true
		// 一个离线控制端过期不能阻止其他身份启动、续期。保留历史绑定但不授权。
		if time.Now().After(cert.NotAfter) {
			continue
		}
		pins[id] = cert
		roots.AddCert(cert)
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs:  roots,
		VerifyConnection: func(state tls.ConnectionState) error {
			// 标准链验证后再精确匹配叶证书，不能仅凭证书中的 ID 授权。
			if len(state.PeerCertificates) != 0 {
				leaf := state.PeerCertificates[0]
				if pin := pins[leaf.Subject.CommonName]; pin != nil && pin.Equal(leaf) {
					return nil
				}
			}
			return errors.New("unregistered controller certificate")
		},
	}, nil
}

func (r *Runtime) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", r.config.Listen)
	if err != nil {
		return fmt.Errorf("listen for Agent connections: %w", err)
	}
	log.Printf("Agent listening on %s", listener.Addr())
	return r.Serve(ctx, listener)
}

func (r *Runtime) Serve(parent context.Context, listener net.Listener) error {
	pair, err := tls.LoadX509KeyPair(r.config.TLSCertFile, r.config.TLSKeyFile)
	if err != nil {
		listener.Close()
		return err
	}
	live := r.liveCertificates(pair)
	live.checkServer()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var mu sync.Mutex
	var handlers sync.WaitGroup
	active := make(map[*controller]*websocket.Conn)
	routes := make(map[*controller]*http.ServeMux, len(r.controllers))
	for _, owner := range r.controllers {
		mux := http.NewServeMux()
		mux.HandleFunc("GET "+agentwire.RenewalPath, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		mux.HandleFunc("POST "+agentwire.RenewalPath, live.renewClient)
		mux.HandleFunc("GET "+p.WebSocketPath, func(w http.ResponseWriter, req *http.Request) {
			ws, err := websocket.Accept(w, req, nil)
			if err != nil {
				return
			}
			defer ws.CloseNow()
			ws.SetReadLimit(p.FrameLimit)
			mu.Lock()
			old := active[owner]
			active[owner] = ws
			mu.Unlock()
			if old != nil {
				_ = old.CloseNow()
			}
			defer func() {
				mu.Lock()
				if active[owner] == ws {
					delete(active, owner)
				}
				mu.Unlock()
			}()
			if err := r.session(ctx, owner, ws, req.TLS != nil); err != nil && ctx.Err() == nil &&
				websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				log.Printf("Agent session %s: %v", owner.id, err)
			}
		})
		mux.HandleFunc(p.TransfersPath, owner.transferHTTP)
		mux.HandleFunc(p.TransfersPath+"/", owner.transferHTTP)
		routes[owner] = mux
	}
	server := &http.Server{
		TLSConfig:         live.listener(),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute,
		WriteTimeout: 2 * time.Minute, IdleTimeout: time.Minute,
		BaseContext: func(net.Listener) context.Context { return ctx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			mu.Lock()
			if ctx.Err() != nil {
				mu.Unlock()
				http.Error(w, "Agent stopping", http.StatusServiceUnavailable)
				return
			}
			handlers.Add(1)
			mu.Unlock()
			defer handlers.Done()
			owner := r.authorized(req)
			if owner == nil {
				w.Header().Set("WWW-Authenticate", `Basic realm="BuildStudio Agent"`)
				http.Error(w, "Agent credentials required", http.StatusUnauthorized)
				return
			}
			routes[owner].ServeHTTP(w, req)
		}),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		_ = server.Close()
	}()
	var cleanup sync.WaitGroup
	cleanup.Go(func() { r.maintainIncoming(ctx) })
	cleanup.Go(func() {
		ticker := time.NewTicker(agentwire.RenewalInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				live.checkServer()
			}
		}
	})
	err = server.ServeTLS(listener, "", "")
	mu.Lock()
	cancel()
	mu.Unlock()
	<-done
	handlers.Wait()
	cleanup.Wait()
	r.wg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (r *Runtime) authorized(req *http.Request) *controller {
	user, password, ok := req.BasicAuth()
	owner := r.controllers[user]
	if !ok || owner == nil || req.TLS == nil || len(req.TLS.VerifiedChains) == 0 ||
		len(req.TLS.PeerCertificates) == 0 || req.TLS.PeerCertificates[0].Subject.CommonName != user {
		return nil
	}
	supplied := sha256.Sum256([]byte(password))
	if subtle.ConstantTimeCompare(supplied[:], owner.passwordHash[:]) != 1 {
		return nil
	}
	return owner
}
