package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
)

func (s ShellConfig) nativeEnabled() bool {
	return s.Enabled && !s.AllowlistEnabled
}

// Each authenticated control connection owns its sessions. Nothing can reopen
// a terminal by replaying its ID on another controller or after reconnect.
type nativeHub struct {
	ctx      context.Context
	ws       *websocket.Conn
	owner    *controller
	config   ShellConfig
	secure   bool
	mu       sync.Mutex
	sessions map[string]*nativeHandle
	jobs     sync.WaitGroup
}

func newNativeHub(ctx context.Context, owner *controller, ws *websocket.Conn, config ShellConfig, secure bool) *nativeHub {
	return &nativeHub{ctx: ctx, owner: owner, ws: ws, secure: secure, config: config, sessions: make(map[string]*nativeHandle)}
}

type nativeCall struct {
	id string
	p.TerminalRequest
}

type nativeHandle struct {
	hub       *nativeHub
	id        string
	ctx       context.Context
	cancel    context.CancelFunc
	filesOnly bool
	commands  chan nativeCall
	files     chan nativeCall
	credits   chan struct{}
}

func (hub *nativeHub) send(kind, correlation string, reply p.TerminalResponse) error {
	// Cancelling an individual operation must not abort a WebSocket write
	// shared by builds, heartbeats and other terminals.
	return agentwire.Send(hub.ctx, hub.ws, kind, correlation, reply)
}

func (hub *nativeHub) dispatch(msg p.Envelope) error {
	req, err := p.Decode[p.TerminalRequest](msg)
	call := nativeCall{id: msg.CorrelationID, TerminalRequest: req}
	reject := func(reason string) error {
		return hub.send(p.TerminalReply, call.id, p.TerminalResponse{SessionID: req.SessionID, Error: reason})
	}
	if !hub.secure || !hub.config.nativeEnabled() {
		return reject("节点未授权原生终端或连接未加密")
	}
	if err != nil || !p.ValidID(req.SessionID) || !p.ValidID(call.id) ||
		(req.Action != p.TermFile && req.File != nil) || (req.Action != p.TermInput && len(req.Data) > 0) {
		return reject("无效的原生终端请求")
	}
	hub.mu.Lock()
	h := hub.sessions[req.SessionID]
	if req.Action == p.TermOpen {
		if h != nil || len(hub.sessions) >= 16 || (!req.FilesOnly && !req.ValidSize()) {
			hub.mu.Unlock()
			return reject("会话重复、尺寸无效或已达到 16 个会话上限")
		}
		ctx, cancel := context.WithCancel(hub.ctx)
		h = &nativeHandle{hub: hub, id: req.SessionID, filesOnly: req.FilesOnly, ctx: ctx, cancel: cancel,
			commands: make(chan nativeCall, 8), files: make(chan nativeCall, 4), credits: make(chan struct{}, p.TerminalWindow)}
		hub.sessions[h.id] = h
		hub.mu.Unlock()
		hub.jobs.Go(func() { h.run(call) })
		return nil
	}
	hub.mu.Unlock()
	if req.Action == p.TermClose {
		if h != nil {
			h.cancel()
		}
		return nil
	}
	if req.Action == p.TermAck {
		if h != nil && req.Credits > 0 && req.Credits <= p.TerminalWindow {
			for range req.Credits {
				select {
				case h.credits <- struct{}{}:
				default:
					return nil
				}
			}
		}
		return nil
	}
	if h == nil || h.ctx.Err() != nil {
		return reject("原生会话已关闭")
	}
	if h.filesOnly && req.Action != p.TermFile {
		return reject("仅文件会话未打开终端")
	}
	queue := h.commands
	switch req.Action {
	case p.TermFile:
		if req.File == nil || len(req.File.Data) > p.FileChunkSize || len(req.File.Path) > 4096 ||
			len(req.File.Destination) > 4096 || len(req.File.Operation) > 32 || len(req.File.TransferID) > 32 {
			return reject("文件请求无效")
		}
		queue = h.files
	case p.TermResize:
		if !req.ValidSize() {
			return reject("终端尺寸无效")
		}
	case p.TermInput:
		if len(req.Data) > p.TerminalInputLimit {
			return reject("终端输入超出上限")
		}
	default:
		return reject("不支持的终端操作")
	}
	// Never block the common socket reader on PTY or filesystem I/O.
	select {
	case queue <- call:
		return nil
	default:
		return reject("会话请求队列已满")
	}
}

func (h *nativeHandle) reply(call nativeCall, file *p.FileReply, err error) {
	response := p.TerminalResponse{SessionID: h.id, File: file}
	if err != nil {
		response.Error = err.Error()
	}
	if h.hub.send(p.TerminalReply, call.id, response) != nil {
		h.cancel()
	}
}

func (h *nativeHandle) run(open nativeCall) {
	hub := h.hub
	defer func() {
		h.cancel()
		hub.mu.Lock()
		delete(hub.sessions, h.id)
		hub.mu.Unlock()
	}()
	dir := hub.config.Directory
	if dir == "" {
		dir = filepath.Join(hub.owner.work, "terminal")
		if err := os.MkdirAll(dir, 0700); err != nil {
			h.reply(open, nil, err)
			return
		}
	}
	files, err := newNativeFiles(dir, open.HostFiles)
	if err != nil {
		h.reply(open, nil, err)
		return
	}
	defer files.close()
	var term nativeTerminal
	if !open.FilesOnly {
		term, err = startNativeTerminal(h.ctx, dir, open.Cols, open.Rows)
		if err != nil {
			h.reply(open, nil, err)
			return
		}
	}
	log.Printf("Agent terminal controller=%s session=%s filesOnly=%t opened", hub.owner.id, h.id, open.FilesOnly)
	defer log.Printf("Agent terminal controller=%s session=%s closed", hub.owner.id, h.id)
	var initial *p.FileReply
	if files.home != "" {
		initial = &p.FileReply{Home: files.home}
	}
	h.reply(open, initial, nil)
	var workers sync.WaitGroup
	if term != nil {
		workers.Go(func() { h.stream(term) })
		workers.Go(func() { h.control(term) })
	}
	workers.Go(func() {
		for h.ctx.Err() == nil {
			select {
			case <-h.ctx.Done():
				return
			case call := <-h.files:
				if h.ctx.Err() != nil {
					return
				}
				reply, err := files.handle(h.ctx, *call.File)
				h.reply(call, &reply, err)
			}
		}
	})
	<-h.ctx.Done()
	if term != nil {
		_ = term.Close()
	}
	workers.Wait()
}

func (h *nativeHandle) control(term nativeTerminal) {
	for h.ctx.Err() == nil {
		select {
		case <-h.ctx.Done():
			return
		case call := <-h.commands:
			var err error
			if call.Action == p.TermResize {
				err = term.Resize(call.Cols, call.Rows)
			} else {
				var n int
				n, err = term.Write(call.Data)
				if n != len(call.Data) && err == nil {
					err = io.ErrShortWrite
				}
			}
			h.reply(call, nil, err)
		}
	}
}

// Limit unconsumed output per terminal. A slow or hidden tab only stalls
// its own PTY, without blocking the WebSocket reader or dropping escape bytes.
func (h *nativeHandle) stream(term nativeTerminal) {
	defer h.cancel()
	buf := make([]byte, p.TerminalChunk)
	for i := 0; h.ctx.Err() == nil; i++ {
		if i >= p.TerminalWindow {
			select {
			case <-h.ctx.Done():
				return
			case <-h.credits:
			}
		}
		n, err := term.Read(buf)
		if n > 0 {
			if e := h.hub.send(p.TerminalOutput, h.id, p.TerminalResponse{SessionID: h.id, Data: buf[:n]}); e != nil {
				return
			}
		}
		if err != nil || n == 0 {
			if h.ctx.Err() != nil {
				return
			}
			result := p.TerminalResponse{SessionID: h.id}
			if exit := term.Wait(); exit != nil && !errors.Is(exit, context.Canceled) {
				result.Error = fmt.Sprintf("终端已退出 · %v", exit)
			}
			_ = h.hub.send(p.TerminalExit, h.id, result)
			return
		}
	}
}
