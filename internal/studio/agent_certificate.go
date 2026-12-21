package studio

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"build-studio/internal/agentwire"
)

// AgentCertificate 只包含公钥证书和展示信息，私钥内容不返回界面。
type AgentCertificate struct {
	Host            string `json:"host"`
	CertificatePath string `json:"certificatePath"`
	KeyPath         string `json:"keyPath"`
	Fingerprint     string `json:"fingerprint"`
	ExpiresAt       string `json:"expiresAt"`
	PEM             string `json:"pem"`
}

const maxCertificateSize = 64 << 10

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// AgentCertificateHost 接受主机名、IP 和带端口的节点地址。证书只绑定实际连接主机。
func AgentCertificateHost(input string) (string, error) {
	value := strings.TrimSpace(input)
	if net.ParseIP(value) == nil {
		if !strings.Contains(value, "://") {
			value = "https://" + value
		}
		address, err := agentwire.NormalizeAddress(value)
		if err != nil {
			return "", fmt.Errorf("请输入 Agent 的 DNS 主机名、IP 或 HTTPS 地址")
		}
		u, _ := url.Parse(address)
		if strings.HasSuffix(u.Host, ":") || (strings.HasPrefix(u.Host, "[") && !strings.Contains(u.Hostname(), ":")) {
			return "", fmt.Errorf("Agent 地址无效")
		}
		if u.Port() != "" {
			if n, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || n == 0 {
				return "", fmt.Errorf("Agent 端口无效")
			}
		}
		value = u.Hostname()
	}
	if ip := net.ParseIP(value); ip != nil {
		if ip.IsUnspecified() {
			return "", fmt.Errorf("请填写桌面端访问节点的实际 IP，不能使用通配监听地址")
		}
		return ip.String(), nil
	}
	host := strings.ToLower(strings.TrimSuffix(value, "."))
	if len(host) > 253 || strings.Trim(host, "0123456789.") == "" {
		return "", fmt.Errorf("请输入有效的 DNS 主机名或 IP")
	}
	for _, label := range strings.Split(host, ".") {
		if !dnsLabel.MatchString(label) {
			return "", fmt.Errorf("主机名只能包含英文、数字、点和连字符，不支持通配符")
		}
	}
	return host, nil
}

// GenerateAgentCertificate 为单个主机签发有效期一年的自签名服务端证书。
func GenerateAgentCertificate(host, directory string) (*AgentCertificate, error) {
	host, err := AgentCertificateHost(host)
	if err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		Subject:               pkix.Name{CommonName: host},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(1, 0, 0),
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(host); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else {
		template.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	defer clear(keyDER)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	defer clear(keyPEM)
	dir, err := newCertificateDirectory(directory)
	if err != nil {
		return nil, fmt.Errorf("创建证书目录失败: %w", err)
	}
	info := agentCertificateInfo(cert)
	info.CertificatePath = filepath.Join(dir, "server.crt")
	info.KeyPath = filepath.Join(dir, "server.key")
	if err := writeCertificateFile(info.CertificatePath, []byte(info.PEM)); err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	if err := writeCertificateFile(info.KeyPath, keyPEM); err != nil {
		_ = os.Remove(info.CertificatePath)
		_ = os.Remove(dir)
		return nil, err
	}
	return info, nil
}

func writeCertificateFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func agentCertificateInfo(cert *x509.Certificate) *AgentCertificate {
	digest := sha256.Sum256(cert.Raw)
	hosts := append([]string{}, cert.DNSNames...)
	for _, ip := range cert.IPAddresses {
		hosts = append(hosts, ip.String())
	}
	return &AgentCertificate{
		Host:        strings.Join(hosts, ", "),
		Fingerprint: "SHA256:" + base64.RawStdEncoding.EncodeToString(digest[:]),
		ExpiresAt:   cert.NotAfter.UTC().Format(time.RFC3339),
		PEM:         string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})),
	}
}

func ReadAgentCertificate(path string) (*AgentCertificate, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxCertificateSize+1))
	if err != nil {
		return nil, err
	}
	cert, err := parseAgentCertificate(string(data))
	if err != nil {
		return nil, err
	}
	info := agentCertificateInfo(cert)
	info.CertificatePath = path
	return info, nil
}

func parseAgentCertificate(value string) (*x509.Certificate, error) {
	return parseServerPin(value, false)
}

func parseServerPin(value string, stored bool) (*x509.Certificate, error) {
	if len(value) > maxCertificateSize {
		return nil, fmt.Errorf("Agent 证书文件不能超过 64 KiB")
	}
	value = strings.TrimSpace(value)
	block, rest := pem.Decode([]byte(value))
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 ||
		strings.Count(value, "-----BEGIN ") != 1 || !strings.HasPrefix(value, "-----BEGIN CERTIFICATE-----") {
		return nil, fmt.Errorf("请选择仅含一张 PEM 服务器证书的 server.crt 文件")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || cert.IsCA || len(cert.IPAddresses)+len(cert.DNSNames) == 0 {
		return nil, fmt.Errorf("需要具有 DNS 主机名或 IP 的服务器证书")
	}
	// 历史绑定可用于验证同密钥续期，TLS 仍会拒绝实际出示的过期证书。
	if now := time.Now(); now.Before(cert.NotBefore) || now.After(cert.NotAfter) && !(stored && agentwire.Renewable(cert, x509.ExtKeyUsageServerAuth)) {
		return nil, fmt.Errorf("Agent 证书已过期或尚未生效")
	}
	return cert, nil
}

func (a *AgentCertificate) forEndpoint(endpoint string) (*x509.Certificate, error) {
	return a.endpointPin(endpoint, false)
}

func (a *AgentCertificate) endpointPin(endpoint string, stored bool) (*x509.Certificate, error) {
	if a == nil {
		return nil, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return nil, fmt.Errorf("已绑定证书的 Agent 必须使用 HTTPS 地址")
	}
	cert, err := parseServerPin(a.PEM, stored)
	if err != nil {
		return nil, err
	}
	if err := cert.VerifyHostname(u.Hostname()); err != nil {
		return nil, fmt.Errorf("证书与 Agent 主机 %s 不匹配", u.Hostname())
	}
	return cert, nil
}
