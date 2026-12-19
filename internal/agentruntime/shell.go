package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"build-studio/internal/agentwire"
	"build-studio/internal/process"
	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
)

type ShellConfig struct {
	Directory        string              `json:"directory,omitempty"`
	Enabled          bool                `json:"enabled"`
	AllowlistEnabled bool                `json:"allowlistEnabled"`
	Allowlist        map[string][]string `json:"allowlist"`
}

func (c Config) validateShell() error {
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return fmt.Errorf("configure both tlsCertFile and tlsKeyFile")
	}
	if !c.Shell.Enabled {
		return nil
	}
	if c.TLSCertFile == "" {
		return fmt.Errorf("shell requires TLS: set tlsCertFile and tlsKeyFile")
	}
	if !c.Shell.AllowlistEnabled {
		if c.Shell.Directory != "" && !filepath.IsAbs(c.Shell.Directory) {
			return fmt.Errorf("shell.directory must be an absolute path")
		}
		return nil
	}
	if len(c.Shell.Allowlist) > 256 {
		return fmt.Errorf("shell.allowlist supports up to 256 commands")
	}
	for name, argv := range c.Shell.Allowlist {
		if !p.ValidLabel(name) || len(argv) == 0 || !filepath.IsAbs(argv[0]) {
			return fmt.Errorf("shell.allowlist: invalid name or missing absolute executable path for %q", name)
		}
		for _, arg := range argv {
			if strings.ContainsRune(arg, 0) {
				return fmt.Errorf("shell.allowlist: invalid argument for %q", name)
			}
		}
	}
	return nil
}

// shellCommand 只接受节点本地配置的别名。命令依附控制连接，断开即停止，不参与任务重发。
func (r *Runtime) shellCommand(session context.Context, owner *controller, ws *websocket.Conn, msg p.Envelope, secure bool, capacity int) error {
	id := msg.CorrelationID
	reply := func(event p.ShellEvent) error {
		return agentwire.Send(session, ws, p.ShellUpdate, id, event)
	}
	if !secure || !r.config.Shell.Enabled || !p.ValidID(id) {
		return reply(p.ShellEvent{State: p.Failed, Error: "节点未开放加密 Shell"})
	}
	if !r.config.Shell.AllowlistEnabled {
		return reply(p.ShellEvent{State: p.Failed, Error: "该节点未启用命令白名单"})
	}
	key := "shell/" + id
	if msg.Type == p.ShellCancel {
		r.mu.Lock()
		cancel := owner.running[key]
		r.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return nil
	}
	request, err := p.Decode[p.ShellRequest](msg)
	argv, allowed := r.config.Shell.Allowlist[request.Name]
	if err != nil || !allowed || len(argv) == 0 {
		return reply(p.ShellEvent{State: p.Failed, Error: "命令不在节点白名单内"})
	}
	r.mu.Lock()
	if owner.running[key] != nil || len(owner.running) >= capacity || r.running >= r.config.MaxConcurrency {
		r.mu.Unlock()
		return reply(p.ShellEvent{State: p.Failed, Error: "Agent 已达到并发上限，请稍后重试"})
	}
	ctx, cancel := context.WithTimeout(session, 2*time.Minute)
	owner.running[key] = cancel
	r.running++
	r.mu.Unlock()
	r.wg.Go(func() {
		defer cancel()
		log.Printf("Agent Shell controller=%s command=%s id=%s started", owner.id, request.Name, id)
		result := r.runShell(ctx, owner, argv, reply)
		r.mu.Lock()
		delete(owner.running, key)
		r.running--
		r.mu.Unlock()
		log.Printf("Agent Shell controller=%s command=%s id=%s state=%s", owner.id, request.Name, id, result.State)
		if session.Err() == nil {
			_ = reply(result)
		}
	})
	return nil
}

func (r *Runtime) runShell(parent context.Context, owner *controller, argv []string, send func(p.ShellEvent) error) p.ShellEvent {
	dir, err := os.MkdirTemp(owner.work, "shell-")
	if err != nil {
		return p.ShellEvent{State: p.Failed, Error: "无法创建命令工作目录"}
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	// 合并两个输出流，限量缓冲。慢连接通过有界通道给进程施加背压。
	chunks := make(chan string, 8)
	done := make(chan error, 1)
	go func() {
		out := &taskOutput{r: r, emit: func(text string) error {
			select {
			case chunks <- text:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
		err := process.Run(ctx, argv[0], dir, argv[1:], nil, out, out)
		// 中断时缓冲区可能只有敏感值的前缀，不能按完整文本放行。
		if ctx.Err() == nil {
			err = errors.Join(err, out.flush(true))
		}
		done <- err
		close(chunks)
	}()

	tick := time.NewTicker(35 * time.Millisecond)
	defer tick.Stop()
	var batch strings.Builder
	total := 0
	for chunks != nil {
		select {
		case text, ok := <-chunks:
			if !ok {
				chunks = nil
			} else {
				total += len(text)
				if total > p.ShellOutputLimit {
					cancel()
					<-done
					return p.ShellEvent{State: p.Failed, Data: batch.String(), Error: "输出超过 4 MiB，已停止命令"}
				}
				batch.WriteString(text)
				if batch.Len() < 32<<10 {
					continue
				}
			}
		case <-tick.C:
		}
		if batch.Len() == 0 {
			continue
		}
		if err := send(p.ShellEvent{State: p.Running, Data: batch.String()}); err != nil {
			cancel()
			<-done
			return p.ShellEvent{State: p.Interrupted, Error: "输出连接已中断"}
		}
		batch.Reset()
	}
	err = <-done
	result := p.ShellEvent{State: outcomeState(ctx, err)}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
	case err == nil:
		result.ExitCode = new(int)
	case errors.As(err, &exit):
		code := exit.ExitCode()
		result.ExitCode = &code
	default:
		result.Error = r.redact(err.Error())
	}
	return result
}
