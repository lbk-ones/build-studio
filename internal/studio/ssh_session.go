package studio

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type SSHConnection struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
}

type SSHHostKey struct {
	Address     string `json:"address"`
	Algorithm   string `json:"algorithm"`
	Fingerprint string `json:"fingerprint"`
}

type SSHOutput struct {
	Data   string `json:"data"`
	Closed bool   `json:"closed"`
	Error  string `json:"error"`
}

type sshSession struct {
	ctx            context.Context
	cancel         context.CancelFunc
	ready          bool // guarded by Studio.mu
	client         *ssh.Client
	terminal       *ssh.Session
	stdin          io.WriteCloser
	output         chan []byte
	exitError      string // read after output is closed
	lastRead       atomic.Int64
	writeMu        sync.Mutex
	files          func() (*sftp.Client, error)
	transferMu     sync.Mutex
	cancelTransfer context.CancelFunc
}

var errUnknownSSHHost = errors.New("请核对 SSH 主机指纹")

// FetchSSHHostKey 仅执行密钥交换，拿到主机公钥后在用户认证前中止。
// 返回的指纹尚未受信任，不读取或修改凭证和 known_hosts。
func FetchSSHHostKey(ctx context.Context, host string) (SSHHostKey, error) {
	_, address, err := endpoint(strings.TrimSpace(host), "22")
	if err != nil {
		return SSHHostKey{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	var result SSHHostKey
	_, err = sshHandshake(ctx, address, deadline, ssh.ClientConfig{
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			result = SSHHostKey{Address: address, Algorithm: key.Type(), Fingerprint: ssh.FingerprintSHA256(key)}
			return errUnknownSSHHost
		},
	})
	if errors.Is(err, errUnknownSSHHost) {
		return result, nil
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return SSHHostKey{}, fmt.Errorf("无法获取 %s 的 SSH 主机指纹，请检查主机和 SSH 端口：%w", address, err)
}

// SSHOpen 只使用选中凭证的当前修订版。未知主机在认证前中止，返回指纹供用户核对。
// 用户确认只对本次连接生效，不能覆盖已固定、已撤销或不匹配的主机密钥。
func (s *Studio) SSHOpen(ctx context.Context, credentialID, revision, confirmedFingerprint string, cols, rows int, filesOnly bool) (SSHConnection, error) {
	return s.openSSH(ctx, nil, credentialID, revision, confirmedFingerprint, cols, rows, filesOnly)
}

func (s *Studio) openSSH(ctx context.Context, scope *agentSSHScope, credentialID, revision, confirmedFingerprint string, cols, rows int, filesOnly bool) (SSHConnection, error) {
	if credentialID == "" || revision == "" {
		return SSHConnection{}, errors.New("请选择 SSH 凭证")
	}
	if !filesOnly && !validSSHSize(cols, rows) {
		return SSHConnection{}, errors.New("无效的终端尺寸")
	}
	sessionID := id()
	h := &sshSession{}
	s.mu.Lock()
	if s.closed || s.restarting || len(s.sshSessions) >= 16 {
		s.mu.Unlock()
		return SSHConnection{}, errors.New("暂时无法创建 SSH 连接，最多同时连接 16 个会话")
	}
	lifetime := context.Background()
	if scope != nil {
		lifetime = scope.ctx
	}
	h.ctx, h.cancel = context.WithCancel(lifetime)
	s.sshSessions[sessionID] = h
	s.wg.Add(1)
	s.mu.Unlock()

	// Wails 调用返回后其上下文即结束，不能把它直接用作会话的生命周期。
	stop := context.AfterFunc(ctx, h.cancel)
	timeout := time.AfterFunc(30*time.Second, h.cancel)
	defer func() {
		if !h.ready {
			stop()
			timeout.Stop()
			s.SSHClose(sessionID)
			s.wg.Done()
		}
	}()

	item, secret, err := s.credentialSecret(credentialID, revision)
	if err != nil {
		return SSHConnection{}, err
	}
	if item.Kind != "ssh" {
		return SSHConnection{}, errors.New("仅支持 SSH 凭证")
	}
	if scope != nil && !scope.matches(item) {
		return SSHConnection{}, errors.New("SSH 凭证与当前节点主机不匹配")
	}
	fingerprint, err := h.connect(item, secret, confirmedFingerprint)
	if errors.Is(err, errUnknownSSHHost) {
		return SSHConnection{Fingerprint: fingerprint}, nil
	}
	if err != nil {
		return SSHConnection{}, fmt.Errorf("SSH 连接失败: %w", err)
	}
	h.files = sync.OnceValues(func() (*sftp.Client, error) {
		client, err := sftp.NewClient(h.client, sftp.UseFstat(true))
		if err != nil {
			return nil, fmt.Errorf("无法打开 SFTP 子系统: %w", err)
		}
		return client, nil
	})
	if filesOnly {
		_, err = h.files()
	} else {
		err = h.openTerminal(cols, rows)
	}
	if err != nil {
		return SSHConnection{}, err
	}
	if !stop() || !timeout.Stop() || h.ctx.Err() != nil {
		return SSHConnection{}, errors.New("SSH 连接已取消或超时")
	}
	h.lastRead.Store(time.Now().Unix())
	s.mu.Lock()
	h.ready = true
	s.mu.Unlock()
	go s.watchSSH(sessionID, h)
	return SSHConnection{ID: sessionID, Fingerprint: fingerprint}, nil
}

func (h *sshSession) connect(item Credential, secret credentialSecret, confirmed string) (string, error) {
	verify, err := sshHostVerifier(item)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("无法读取 known_hosts: %w", err)
	}
	var fingerprint string
	h.client, err = dialSSH(h.ctx, item, secret, func(addr string, remote net.Addr, key ssh.PublicKey) error {
		// 被凭证拒绝的密钥可能来自另一次算法协商，不能作为会话指纹。
		trusted := false
		if verify != nil {
			checkErr := verify(addr, remote, key)
			var unknown *knownhosts.KeyError
			if checkErr != nil && (!errors.As(checkErr, &unknown) || len(unknown.Want) != 0) {
				return checkErr
			}
			trusted = checkErr == nil
		}
		current := ssh.FingerprintSHA256(key)
		if fingerprint == "" {
			fingerprint = current
		}
		if current != fingerprint || confirmed != "" && confirmed != current {
			return errors.New("SSH 主机指纹发生变化，连接已拒绝")
		}
		if !trusted && confirmed == "" {
			return errUnknownSSHHost
		}
		return nil
	})
	return fingerprint, err
}

func validSSHSize(cols, rows int) bool {
	return cols > 0 && cols <= 1000 && rows > 0 && rows <= 1000
}

func (h *sshSession) openTerminal(cols, rows int) error {
	term, err := h.client.NewSession()
	if err != nil {
		return err
	}
	h.terminal = term
	h.output = make(chan []byte, 32)
	term.Stdout, term.Stderr = h, h
	h.stdin, err = term.StdinPipe()
	if err != nil {
		return err
	}
	if err = term.RequestPty("xterm-256color", rows, cols, ssh.TerminalModes{}); err != nil {
		return fmt.Errorf("服务器拒绝分配终端: %w", err)
	}
	if err = term.Shell(); err != nil {
		return fmt.Errorf("服务器拒绝启动 Shell: %w", err)
	}
	return nil
}

// Write 将终端输出送入有界队列，前端渲染慢时由 SSH 窗口自然反压。
func (h *sshSession) Write(p []byte) (int, error) {
	select {
	case h.output <- bytes.Clone(p):
		return len(p), nil
	case <-h.ctx.Done():
		return 0, h.ctx.Err()
	}
}

func (s *Studio) watchSSH(sessionID string, h *sshSession) {
	defer s.wg.Done()
	defer s.SSHClose(sessionID)
	go h.keepAlive()
	if h.terminal == nil {
		// 仅文件连接的 SFTP 子系统已在 SSHOpen 中打开。
		files, _ := h.files()
		_ = files.Wait()
		return
	}
	if err := h.terminal.Wait(); err != nil {
		h.exitError = err.Error()
	}
	close(h.output)
	// 给前端留出读取最后一批输出与退出状态的时间。
	select {
	case <-h.ctx.Done():
	case <-time.After(30 * time.Second):
	}
}

func (h *sshSession) keepAlive() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-ticker.C:
			if time.Now().Unix()-h.lastRead.Load() > 120 {
				h.cancel() // 页面刷新后不再有人读取该会话。
				return
			}
			timer := time.AfterFunc(15*time.Second, h.cancel)
			_, _, err := h.client.SendRequest("keepalive@openssh.com", true, nil)
			timer.Stop()
			if err != nil {
				return
			}
		}
	}
}

func (s *Studio) sshSession(sessionID string) (*sshSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.sshSessions[sessionID]
	if h == nil || !h.ready || h.ctx.Err() != nil {
		return nil, errors.New("SSH 连接已关闭")
	}
	return h, nil
}

func (s *Studio) SSHClose(sessionID string) {
	s.mu.Lock()
	h := s.sshSessions[sessionID]
	delete(s.sshSessions, sessionID)
	s.mu.Unlock()
	if h != nil {
		h.cancel()
	}
}

// SSHRead 在空闲时长轮询，有数据时将短时间内的输出合并为一帧。
// 直接传输字节，避免拆包截断 UTF-8 字符或终端转义序列。
func (s *Studio) SSHRead(ctx context.Context, sessionID string) (SSHOutput, error) {
	h, err := s.sshSession(sessionID)
	if err != nil {
		return SSHOutput{Closed: true}, nil
	}
	// 仅文件连接的输出队列为 nil，只监听断开、超时与取消。
	h.lastRead.Store(time.Now().Unix())
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	var batch []byte
	for len(batch) < 64<<10 {
		select {
		case <-ctx.Done():
			return SSHOutput{}, ctx.Err()
		case <-h.ctx.Done():
			return SSHOutput{Closed: true}, nil
		case <-timer.C:
			return SSHOutput{Data: base64.StdEncoding.EncodeToString(batch)}, nil
		case data, ok := <-h.output:
			if !ok {
				s.SSHClose(sessionID)
				return SSHOutput{Data: base64.StdEncoding.EncodeToString(batch), Closed: true, Error: h.exitError}, nil
			}
			if batch == nil {
				batch = data
				timer.Reset(6 * time.Millisecond)
			} else {
				batch = append(batch, data...)
			}
		}
	}
	return SSHOutput{Data: base64.StdEncoding.EncodeToString(batch)}, nil
}

func (s *Studio) SSHWrite(sessionID, data string) error {
	h, err := s.sshSession(sessionID)
	if err != nil {
		return err
	}
	if h.terminal == nil || len(data) > 256<<10 {
		return errors.New("终端不可用或单次输入超过 256 KiB")
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	_, err = io.WriteString(h.stdin, data)
	return err
}

func (s *Studio) SSHResize(sessionID string, cols, rows int) error {
	h, err := s.sshSession(sessionID)
	if err != nil {
		return err
	}
	if h.terminal == nil || !validSSHSize(cols, rows) {
		return errors.New("终端不可用或尺寸无效")
	}
	return h.terminal.WindowChange(rows, cols)
}
