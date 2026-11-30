package agentruntime

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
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
	mux := http.NewServeMux()
	var mu sync.Mutex
	var handlers sync.WaitGroup
	var active *websocket.Conn
	mux.HandleFunc("GET "+p.WebSocketPath, func(w http.ResponseWriter, req *http.Request) {
		ws, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ws.SetReadLimit(p.FrameLimit)
		mu.Lock()
		old := active
		active = ws
		mu.Unlock()
		if old != nil {
			_ = old.CloseNow()
		}
		defer func() {
			mu.Lock()
			if active == ws {
				active = nil
			}
			mu.Unlock()
		}()
		if err := r.session(ctx, ws); err != nil && ctx.Err() == nil &&
			websocket.CloseStatus(err) != websocket.StatusNormalClosure {
			log.Printf("Agent session: %v", err)
		}
	})
	mux.HandleFunc(p.TransfersPath, r.transferHTTP)
	mux.HandleFunc(p.TransfersPath+"/", r.transferHTTP)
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
			if !r.authorized(req) {
				w.Header().Set("WWW-Authenticate", `Basic realm="BuildStudio Agent"`)
				http.Error(w, "Agent credentials required", http.StatusUnauthorized)
				return
			}
			mux.ServeHTTP(w, req)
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
	err := server.Serve(listener)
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

func (r *Runtime) authorized(req *http.Request) bool {
	user, password, ok := req.BasicAuth()
	supplied := sha256.Sum256([]byte(password))
	expected := sha256.Sum256([]byte(r.config.Password))
	return ok && user == r.config.AgentID && subtle.ConstantTimeCompare(supplied[:], expected[:]) == 1
}
