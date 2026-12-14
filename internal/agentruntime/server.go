package agentruntime

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
)

func (r *Runtime) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", r.config.Listen)
	if err != nil {
		return fmt.Errorf("listen for Agent connections: %w", err)
	}
	log.Printf("Agent listening on %s", listener.Addr())
	return r.Serve(ctx, listener)
}

func (r *Runtime) Serve(parent context.Context, listener net.Listener) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var mu sync.Mutex
	var handlers sync.WaitGroup
	active := make(map[*controller]*websocket.Conn)
	routes := make(map[*controller]*http.ServeMux, len(r.controllers))
	for _, owner := range r.controllers {
		mux := http.NewServeMux()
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
	var err error
	if r.config.TLSCertFile != "" {
		server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS13}
		err = server.ServeTLS(listener, r.config.TLSCertFile, r.config.TLSKeyFile)
	} else {
		err = server.Serve(listener)
	}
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
	if !ok || owner == nil {
		return nil
	}
	supplied := sha256.Sum256([]byte(password))
	if subtle.ConstantTimeCompare(supplied[:], owner.passwordHash[:]) != 1 {
		return nil
	}
	return owner
}
