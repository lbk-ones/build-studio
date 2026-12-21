package agentwire

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
)

const TransferTokenHeader = "X-BuildStudio-Transfer-Token"

// Allow time for the Agent to verify an entire large file.
const UploadCompletionTimeout = 15 * time.Minute

type Client struct {
	endpoint string
	agentID  string
	password string
	http     *http.Client
	server   atomic.Pointer[x509.Certificate]
	identity atomic.Pointer[tls.Certificate]
}

func NormalizeAddress(value string) (string, error) {
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.Scheme != "https" ||
		(u.Path != "" && u.Path != "/") || u.RawPath != "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("Agent 仅支持 HTTPS，请填写 https://主机:端口")
	}
	u.Path = ""
	return u.String(), nil
}

func ValidPassword(value string) bool {
	if len(value) == 0 || len(value) > 256 {
		return false
	}
	for _, ch := range value {
		if ch < 32 || ch == 127 {
			return false
		}
	}
	return true
}

// NewClient 为该节点的 WebSocket 以及文件传输创建独立的双向 TLS 配置。
// 未指定证书时由系统验证。指定后仍验证主机名和有效期，并要求服务端出示这张证书。
func NewClient(endpoint, agentID, password string, certificate *x509.Certificate, identity tls.Certificate) *Client {
	c := &Client{endpoint: endpoint, agentID: agentID, password: password}
	c.server.Store(certificate)
	c.identity.Store(&identity)
	transport := &http.Transport{
		IdleConnTimeout: time.Minute,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, fmt.Errorf("Agent 不允许明文连接")
		},
		DialTLSContext: c.dialTLS,
	}
	c.http = &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return c
}

func (c *Client) dialTLS(ctx context.Context, network, address string) (net.Conn, error) {
	old := c.server.Load()
	conn, err := c.dialPinned(ctx, network, address, old)
	var failed *tls.CertificateVerificationError
	if err == nil || old == nil || !errors.As(err, &failed) || len(failed.UnverifiedCertificates) != 1 {
		return conn, err
	}
	// 失败握手的证书只能作为候选。第二次独立握手仍执行标准链、有效期、主机名和精确绑定校验。
	next := failed.UnverifiedCertificates[0]
	if !ValidRenewal(old, next, x509.ExtKeyUsageServerAuth) {
		return nil, err
	}
	conn, err = c.dialPinned(ctx, network, address, next)
	if err == nil && !c.server.CompareAndSwap(old, next) && !c.server.Load().Equal(next) {
		conn.Close()
		return nil, errors.New("服务端证书已变化，请重试")
	}
	return conn, err
}

func (c *Client) dialPinned(ctx context.Context, network, address string, certificate *x509.Certificate) (net.Conn, error) {
	config := &tls.Config{MinVersion: tls.VersionTLS13}
	if certificate != nil {
		roots := x509.NewCertPool()
		roots.AddCert(certificate)
		config.RootCAs = roots
		config.VerifyConnection = func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || !state.PeerCertificates[0].Equal(certificate) {
				return fmt.Errorf("Agent 服务器证书与节点绑定的证书不一致")
			}
			return nil
		}
	}
	// 每次握手独立记录证书请求，避免向只支持单向 TLS 的旧 Agent 发送口令。
	requested := false
	config.GetClientCertificate = func(info *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		identity := c.identity.Load()
		if len(identity.Certificate) == 0 || info.SupportsCertificate(identity) != nil {
			return nil, fmt.Errorf("请核对 Agent 的 controllerCertificates 与本机客户端证书")
		}
		requested = true
		return identity, nil
	}
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: config}
	conn, err := dialer.DialContext(ctx, network, address)
	if err == nil && !requested {
		conn.Close()
		return nil, fmt.Errorf("Agent 未请求客户端证书，请升级并配置双向 TLS")
	}
	return conn, err
}

func (c *Client) ServerCertificate() *x509.Certificate { return c.server.Load() }
func (c *Client) ProbeIdentity(ctx context.Context, pair tls.Certificate) error {
	probe := NewClient(c.endpoint, c.agentID, c.password, c.server.Load(), pair)
	defer probe.Close()
	return probe.SyncCertificate(ctx, "")
}
func (c *Client) Identity() tls.Certificate { return *c.identity.Load() }
func (c *Client) UseIdentity(pair tls.Certificate) {
	c.identity.Store(&pair)
	c.http.CloseIdleConnections()
}

// 空内容用于以全新的 mTLS 连接确认当前绑定，非空时只提交本机续期公钥证书。
func (c *Client) SyncCertificate(ctx context.Context, public string) error {
	method := http.MethodGet
	if public != "" {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+RenewalPath, strings.NewReader(public))
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.agentID, c.password)
	req.Close = true
	c.http.CloseIdleConnections()
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("Agent 证书同步失败 (HTTP %d)", resp.StatusCode)
	}
	return nil
}

func (c *Client) Close() { c.http.CloseIdleConnections() }

// Secure 使用规范化的地址，Dial 禁止跳转且始终验证服务器证书。
func (c *Client) Secure() bool { return strings.HasPrefix(c.endpoint, "https://") }

func (c *Client) Dial(ctx context.Context) (*websocket.Conn, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+p.WebSocketPath, nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(c.agentID, c.password)
	ws, response, err := websocket.Dial(ctx, req.URL.String(), &websocket.DialOptions{
		HTTPClient: c.http, HTTPHeader: req.Header,
	})
	if err != nil {
		if response != nil {
			if response.StatusCode == http.StatusUnauthorized {
				return nil, fmt.Errorf("Agent 拒绝认证，请检查客户端证书对应的节点 ID 和连接口令")
			}
			return nil, fmt.Errorf("Agent WebSocket 握手失败 (HTTP %d)", response.StatusCode)
		}
		return nil, err
	}
	ws.SetReadLimit(p.FrameLimit)
	return ws, nil
}

func (c *Client) transferRequest(ctx context.Context, method, path, token string, data []byte, headers map[string]string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, c.endpoint+p.TransfersPath+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	request.SetBasicAuth(c.agentID, c.password)
	if token != "" {
		request.Header.Set(TransferTokenHeader, token)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return nil, fmt.Errorf("transfer %s failed (HTTP %d)", method, response.StatusCode)
	}
	return response, nil
}

func RetryTransfer(ctx context.Context, action func(context.Context) error) error {
	return retryTransfer(ctx, 90*time.Second, action)
}

func retryTransfer(ctx context.Context, timeout time.Duration, action func(context.Context) error) error {
	var err error
	for attempt := range 4 {
		request, cancel := context.WithTimeout(ctx, timeout)
		err = action(request)
		cancel()
		if err == nil {
			return nil
		}
		if attempt == 3 {
			break
		}
		timer := time.NewTimer(time.Duration(1<<attempt) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}

func ValidTransfer(t p.Transfer, direction string) bool {
	return p.ValidID(t.ID) && p.ValidID(t.Token) && p.ValidSHA(t.SHA256) && t.Direction == direction &&
		t.Size >= 0 && t.Size <= FileLimit && t.ChunkSize == ChunkSize
}

func (c *Client) Download(ctx context.Context, task p.TaskRef, t p.Transfer, file string) error {
	if !task.Valid() || !ValidTransfer(t, "upload") {
		return fmt.Errorf("invalid download manifest")
	}
	if size, digest, err := Digest(ctx, file); err == nil && size == t.Size && digest == t.SHA256 {
		return nil
	}
	part := file + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	offset := min(info.Size(), t.Size)
	if offset != t.Size {
		offset -= offset % t.ChunkSize
	}
	if err := f.Truncate(offset); err != nil {
		return err
	}
	for offset < t.Size {
		chunk := min(t.ChunkSize, t.Size-offset)
		err := RetryTransfer(ctx, func(request context.Context) error {
			response, err := c.transferRequest(request, http.MethodGet, "/artifacts/"+task.Key()+"/"+t.ID+"/content", t.Token, nil, map[string]string{
				"Range": fmt.Sprintf("bytes=%d-%d", offset, offset+chunk-1), "X-Chunk-Offset": strconv.FormatInt(offset, 10),
			})
			if err != nil {
				return err
			}
			defer response.Body.Close()
			data, err := io.ReadAll(io.LimitReader(response.Body, chunk+1))
			if err != nil || response.StatusCode != http.StatusPartialContent || int64(len(data)) != chunk ||
				response.Header.Get("X-Chunk-SHA256") != fmt.Sprintf("%x", sha256.Sum256(data)) {
				return fmt.Errorf("download chunk integrity check failed")
			}
			_, err = f.WriteAt(data, offset)
			return err
		})
		if err != nil {
			return err
		}
		offset += chunk
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	size, digest, err := Digest(ctx, part)
	if err != nil || size != t.Size || digest != t.SHA256 {
		_ = os.Remove(part)
		return fmt.Errorf("download integrity check failed")
	}
	return os.Rename(part, file)
}

func (c *Client) Upload(ctx context.Context, t p.Transfer, filename string, report ToolProgress) error {
	if !ValidTransfer(t, "download") {
		return fmt.Errorf("invalid incoming transfer manifest")
	}
	report.Step(p.ToolUploading, 0, t.Size)
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	if err := RetryTransfer(ctx, func(request context.Context) error {
		response, err := c.transferRequest(request, http.MethodPost, "", "", data, map[string]string{"Content-Type": "application/json"})
		if err != nil {
			return err
		}
		return response.Body.Close()
	}); err != nil {
		return err
	}
	base := "/" + t.ID
	var state p.TransferStatus
	if err := RetryTransfer(ctx, func(request context.Context) error {
		response, err := c.transferRequest(request, http.MethodGet, base, t.Token, nil, nil)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		return json.NewDecoder(io.LimitReader(response.Body, 128<<10)).Decode(&state)
	}); err != nil {
		return err
	}
	if state.Complete {
		report.Step(p.ToolUploading, t.Size, t.Size)
		return nil
	}
	file, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer file.Close()
	received := make(map[int]bool, len(state.Received))
	var uploaded int64
	for _, index := range state.Received {
		if index >= 0 && int64(index) < (t.Size+t.ChunkSize-1)/t.ChunkSize && !received[index] {
			received[index] = true
			uploaded += min(t.ChunkSize, t.Size-int64(index)*t.ChunkSize)
		}
	}
	report.Step(p.ToolUploading, uploaded, t.Size)
	for offset := int64(0); offset < t.Size; offset += t.ChunkSize {
		index := int(offset / t.ChunkSize)
		if received[index] {
			continue
		}
		buf := make([]byte, min(t.ChunkSize, t.Size-offset))
		if _, err := file.ReadAt(buf, offset); err != nil {
			return err
		}
		headers := map[string]string{"X-Chunk-SHA256": fmt.Sprintf("%x", sha256.Sum256(buf))}
		if err := RetryTransfer(ctx, func(request context.Context) error {
			response, err := c.transferRequest(request, http.MethodPut, base+"/chunks/"+strconv.Itoa(index), t.Token, buf, headers)
			if err != nil {
				return err
			}
			return response.Body.Close()
		}); err != nil {
			return err
		}
		uploaded += int64(len(buf))
		report.Step(p.ToolUploading, uploaded, t.Size)
	}
	report.Step(p.ToolUploadVerify, 0, 0)
	return retryTransfer(ctx, UploadCompletionTimeout, func(request context.Context) error {
		response, err := c.transferRequest(request, http.MethodPost, base+"/complete", t.Token, nil, nil)
		if err != nil {
			return err
		}
		return response.Body.Close()
	})
}
