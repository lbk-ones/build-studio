package studio

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type AgentDeployRequest struct {
	Node                 AgentNodeRequest    `json:"node"`
	CredentialID         string              `json:"credentialId"`
	Revision             string              `json:"revision"`
	ConfirmedFingerprint string              `json:"confirmedFingerprint"`
	Autostart            bool                `json:"autostart"`
	Overwrite            bool                `json:"overwrite,omitempty"`
	ShellEnabled         *bool               `json:"shellEnabled,omitempty"`
	Database             *AgentDatabaseSetup `json:"database,omitempty"`
}

// AgentDatabaseSetup exposes deployment policy only. A JDK executable
// override can be set solely in the Agent's local configuration.
type AgentDatabaseSetup struct {
	Enabled      bool     `json:"enabled"`
	ReadOnly     bool     `json:"readOnly"`
	FileAccess   bool     `json:"fileAccess"`
	AllowedHosts []string `json:"allowedHosts"`
	MaxSessions  int      `json:"maxSessions"`
	IdleMinutes  int      `json:"idleMinutes"`
}

type AgentDeployResult struct {
	Fingerprint string `json:"fingerprint"`
	NodeID      string `json:"nodeId"`
	Arch        string `json:"arch"`
	Directory   string `json:"directory"`
	Service     string `json:"service"`
	UserService bool   `json:"userService"`
	TestError   string `json:"testError"`
	Warning     string `json:"warning,omitempty"`
}

// 新装、更新和重启共用任务槽，避免同时操作同一台机器或在维护时重启桌面端。
func (s *Studio) beginAgentDeployment(ctx context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed || s.restarting || s.agentDeployCancel != nil {
		s.mu.Unlock()
		return nil, nil, errors.New("应用正在退出或已有 Agent 部署、更新或重启任务")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	s.agentDeployCancel = cancel
	s.wg.Add(1)
	s.mu.Unlock()
	return ctx, func() {
		cancel()
		s.mu.Lock()
		s.agentDeployCancel = nil
		s.mu.Unlock()
		s.wg.Done()
	}, nil
}

func (s *Studio) agentDeploySSH(ctx context.Context, host, credentialID, revision, confirmed string) (*ssh.Client, string, error) {
	if credentialID == "" || revision == "" {
		return nil, "", errors.New("请选择 SSH 凭证")
	}
	item, secret, err := s.credentialSecret(credentialID, revision)
	if err != nil {
		return nil, "", err
	}
	scope := agentSSHScope{host: host}
	if !scope.matches(item) {
		return nil, "", errors.New("SSH 凭证的主机与 Agent 地址不一致")
	}
	session := &sshSession{ctx: ctx}
	fingerprint, err := session.connect(item, secret, confirmed)
	if errors.Is(err, errUnknownSSHHost) {
		return nil, fingerprint, nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("SSH 连接失败：%w", err)
	}
	return session.client, "", nil
}

func (target deployHost) program(programs fs.FS) ([]byte, error) {
	packed, err := fs.ReadFile(programs, "agentbin/buildstudio-agent-linux-"+target.arch+".zst")
	if err != nil || len(packed) == 0 {
		return nil, fmt.Errorf("桌面端未内置 Linux %s Agent，请重新构建桌面程序", target.arch)
	}
	decoder, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20))
	if err != nil {
		return nil, err
	}
	defer decoder.Close()
	program, err := decoder.DecodeAll(packed, nil)
	if err != nil || len(program) == 0 {
		return nil, fmt.Errorf("内置 Linux %s Agent 解压校验失败，请重新构建桌面程序", target.arch)
	}
	return program, nil
}

// DeployAgent 默认仅新装。覆盖部署同样需要确认 SSH 主机并使用新生成的节点身份。
func (s *Studio) DeployAgent(ctx context.Context, request AgentDeployRequest, cert AgentCertificate, programs fs.FS, report func(string)) (AgentDeployResult, error) {
	var result AgentDeployResult
	ctx, done, err := s.beginAgentDeployment(ctx)
	if err != nil {
		return result, err
	}
	defer done()

	node := request.Node
	if err := node.normalize(true); err != nil {
		return result, err
	}
	if !node.Enabled || node.TLSCertificate == nil || *node.TLSCertificate != cert.PEM {
		return result, errors.New("自动部署需要启用节点并使用刚生成的 HTTPS 证书")
	}
	if _, err := cert.forEndpoint(node.Address); err != nil {
		return result, err
	}
	host, err := AgentCertificateHost(node.Address)
	if err != nil {
		return result, err
	}
	nodes, err := s.Agents()
	if err != nil {
		return result, err
	}
	port := deployPort(node.Address)
	config, err := s.defaultAgentConfig(node.ID, node.Password)
	if err != nil {
		return result, err
	}
	// 仅一键新装默认开启原生终端。手动配置和原地更新沿用各自的 Shell 策略。
	config.Shell.Enabled = request.ShellEnabled == nil || *request.ShellEnabled
	config.Shell.AllowlistEnabled = false
	listen := "0.0.0.0"
	if strings.Contains(host, ":") {
		listen = "::"
	}
	config.Listen = net.JoinHostPort(listen, port)
	if policy := request.Database; policy != nil && policy.Enabled {
		config.Database.Enabled = true
		config.Database.FileAccess = policy.FileAccess
		config.Database.ReadOnly = policy.ReadOnly
		config.Database.MaxSessions = policy.MaxSessions
		config.Database.IdleMinutes = policy.IdleMinutes
		config.Database.AllowedHosts = append([]string{}, policy.AllowedHosts...)
		if err := config.ValidateDatabase(); err != nil {
			return result, fmt.Errorf("数据库中转配置无效，请检查连接上限、空闲时间和目标列表: %w", err)
		}
	}
	var replaced *AgentNode
	for _, existing := range nodes {
		if existing.ID == node.ID {
			return result, errors.New("此节点 ID 已登记，请重新生成配置")
		}
		existingHost, err := AgentCertificateHost(existing.Address)
		if err != nil || existingHost != host || deployPort(existing.Address) != port {
			continue
		}
		if !request.Overwrite {
			return result, errors.New("此地址已登记，请在已有节点中测试连接，或选择覆盖已有服务")
		}
		if replaced != nil {
			return result, errors.New("此地址已登记多个节点，无法确定要覆盖的节点")
		}
		replaced = &existing
	}
	report("验证 SSH 主机并登录")
	client, fingerprint, err := s.agentDeploySSH(ctx, host, request.CredentialID, request.Revision, request.ConfirmedFingerprint)
	if err != nil || fingerprint != "" {
		return AgentDeployResult{Fingerprint: fingerprint}, err
	}
	defer client.Close()
	report("检查 Linux 架构、端口和运行环境")
	target, err := inspectDeployHost(client, port, request.Autostart)
	if err != nil {
		return result, err
	}
	if replaced != nil {
		release, err := s.reserveOverwrite(*replaced)
		if err != nil {
			return result, err
		}
		defer release()
	}
	program, err := target.program(programs)
	if err != nil {
		return result, err
	}
	key, err := deploymentKey(cert)
	if err != nil {
		return result, err
	}
	defer clear(key)
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return result, err
	}
	defer clear(data)
	files := []deployFile{
		{"buildstudio-agent", program, 0700},
		{"server.crt", []byte(cert.PEM), 0600},
		{"server.key", key, 0600},
		{"agent.json", data, 0600},
	}
	if target.service != "" {
		files = append(files, deployFile{target.service, []byte(target.unit()), 0600})
	}
	remote, err := sftp.NewClient(client)
	if err != nil {
		return result, fmt.Errorf("打开 SFTP 失败：%w", err)
	}
	defer remote.Close()
	var previous *deployHost
	if request.Overwrite {
		report("核对原安装目录、节点身份和服务归属")
		previous, err = target.previousInstallation(client, remote, port, replaced, nodes, node.ID)
		if err != nil {
			return result, err
		}
	}
	if previous == nil {
		if err := target.check(client, port); err != nil {
			return result, err
		}
		if err := target.install(client, remote, files, report); err != nil {
			return result, err
		}
	} else {
		result.Warning, err = target.overwrite(ctx, client, remote, *previous, files, port, report)
		if err != nil {
			return result, err
		}
	}
	// 断开 SSH 后再测试，确保 Agent 不依赖部署用的会话。
	_ = client.Close()
	report("登记节点并验证双向 TLS 证书")
	if _, err := s.saveAgent(node, true, request.CredentialID, replaced); err != nil {
		return result, fmt.Errorf("Agent 已在 %s 启动，但节点登记失败，请保留配置并手动添加：%w", target.dir, err)
	}
	result.NodeID, result.Arch, result.Directory = node.ID, target.arch, target.dir
	result.Service, result.UserService = target.service, target.service != "" && !target.root
	report("等待 Agent 上线并测试连接")
	// 已启动的服务可能还在初始化。保留登记结果，避免网络故障时重复部署。
	if err := s.waitAgent(ctx, node.ID); err != nil {
		result.TestError = err.Error()
	}
	return result, nil
}

func deployPort(address string) string {
	endpoint, _ := url.Parse(address) // 调用前已规范化地址。
	if port := endpoint.Port(); port != "" {
		return port
	}
	if endpoint.Scheme == "http" {
		return "80"
	}
	return "443"
}

func (s *Studio) waitAgent(ctx context.Context, id string) error {
	var err error
	for range 3 {
		err = s.TestAgent(ctx, id)
		if err == nil || ctx.Err() != nil {
			break
		}
	}
	return err
}

func deploymentKey(cert AgentCertificate) ([]byte, error) {
	f, err := os.Open(cert.KeyPath)
	if err != nil {
		return nil, errors.New("无法读取生成的 server.key，请重新生成证书")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxCertificateSize+1))
	defer clear(data)
	if err != nil || len(data) > maxCertificateSize {
		return nil, errors.New("无法读取证书私钥")
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" || len(block.Headers) != 0 || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("生成的私钥格式已变化，请重新生成证书")
	}
	defer clear(block.Bytes)
	key := pem.EncodeToMemory(block)
	if _, err := tls.X509KeyPair([]byte(cert.PEM), key); err != nil {
		clear(key)
		return nil, errors.New("服务器证书和私钥不匹配，请重新生成证书")
	}
	return key, nil
}

type deployFile struct {
	name string
	data []byte
	mode os.FileMode
}

func (d deployFile) upload(client *sftp.Client, dst string) error {
	file, err := client.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	if err = file.Chmod(d.mode); err == nil {
		_, err = file.ReadFrom(bytes.NewReader(d.data))
	}
	if err = errors.Join(err, file.Close()); err != nil {
		_ = client.Remove(dst)
	}
	return err
}

func (target deployHost) install(conn *ssh.Client, client *sftp.Client, files []deployFile, report func(string)) error {
	if err := target.upload(conn, client, files, report); err != nil {
		return err
	}
	report("启动 Agent")
	return target.start(conn)
}

func (target deployHost) upload(conn *ssh.Client, client *sftp.Client, files []deployFile, report func(string)) error {
	if err := client.Mkdir(target.dir); err != nil {
		return fmt.Errorf("无法新建 %s，请检查权限或已有安装：%w", target.dir, err)
	}
	verified := false
	uploaded := 0
	defer func() {
		if !verified {
			target.removeUpload(client, files[:uploaded])
		}
	}()
	if err := client.Chmod(target.dir, 0700); err != nil {
		return fmt.Errorf("无法保护 Agent 目录：%w", err)
	}
	var hashes strings.Builder
	for _, file := range files {
		report("上传 " + file.name)
		if err := file.upload(client, path.Join(target.dir, file.name)); err != nil {
			return fmt.Errorf("上传 %s 失败：%w", file.name, err)
		}
		uploaded++
		fmt.Fprintf(&hashes, "%x  %s\n", sha256.Sum256(file.data), file.name)
	}
	report("校验上传文件")
	if err := verifyDeployFiles(conn, target.dir, hashes.String()); err != nil {
		return err
	}
	if target.service != "" && !target.root {
		report("启用用户开机自启")
		if err := enableDeployLinger(conn); err != nil {
			return err
		}
	}
	verified = true
	return nil
}

// 只清理本次成功上传的文件。
func (target deployHost) removeUpload(client *sftp.Client, files []deployFile) {
	for _, file := range files {
		_ = client.Remove(path.Join(target.dir, file.name))
	}
	_ = client.RemoveDirectory(target.dir)
}

func verifyDeployFiles(conn *ssh.Client, dir, hashes string) error {
	verify, err := conn.NewSession()
	if err != nil {
		return err
	}
	defer verify.Close()
	verify.Stdin = strings.NewReader(hashes)
	if err := verify.Run("cd " + dir + " && sha256sum --check --status -"); err != nil {
		return fmt.Errorf("远程文件 SHA-256 校验失败：%w", err)
	}
	return nil
}
