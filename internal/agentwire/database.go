package agentwire

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"strings"
	"time"

	"build-studio/internal/dbdrivers"
	p "build-studio/pkg/agentprotocol"
)

// DatabaseEndpoint is deliberately narrower than a JDBC URL. The Agent
// constructs the URL and resolves the class path using its own catalog.
type DatabaseEndpoint struct {
	Pool               p.DBPoolSettings  `json:"pool,omitzero"`
	Engine             string            `json:"engine"`
	DriverID           string            `json:"driverId"`
	Host               string            `json:"host"`
	Database           string            `json:"database"`
	User               string            `json:"user"`
	Password           string            `json:"password"`
	SentinelPassword   string            `json:"sentinelPassword,omitempty"`
	Port               int               `json:"port"`
	SSL                bool              `json:"ssl"`
	TrustedCertificate string            `json:"trustedCertificate,omitempty"`
	ReadOnly           bool              `json:"readOnly"`
	Options            map[string]string `json:"options,omitempty"`
}

// Only accept a single public X.509 trust anchor. Never relay a key, a JKS
// path or driver-specific certificate verification options.
func DatabaseCertificate(value string, ssl bool, host string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if !ssl || len(value) > 64<<10 || !strings.HasPrefix(value, "-----BEGIN CERTIFICATE-----") || strings.Count(value, "-----BEGIN ") != 1 {
		return "", errors.New("启用 TLS 后可指定一张 PEM 格式的数据库 CA 或服务器证书")
	}
	// MySQL's generated ca.pem can have a single trailing C terminator.
	// Never truncate at an embedded NUL or ignore an appended second block.
	value = strings.TrimSpace(strings.TrimSuffix(value, "\x00"))
	block, rest := pem.Decode([]byte(value))
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 || len(block.Headers) != 0 {
		return "", errors.New("数据库证书格式无效，请勿包含私钥或其他内容")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || time.Now().Before(cert.NotBefore) || time.Now().After(cert.NotAfter) {
		return "", errors.New("数据库证书无效或已过期")
	}
	if !cert.IsCA && cert.VerifyHostname(host) != nil {
		return "", errors.New("数据库服务器证书与填写的主机名或 IP 不符")
	}
	return string(pem.EncodeToMemory(block)), nil
}

type DatabaseRequest struct {
	Operation string            `json:"operation"`
	SessionID string            `json:"sessionId,omitempty"`
	DriverID  string            `json:"driverId,omitempty"`
	Endpoint  *DatabaseEndpoint `json:"endpoint,omitempty"`
	Request   *p.DBRequest      `json:"request,omitempty"`
}

type DatabaseResult struct {
	Response p.DBResponse       `json:"response"`
	Drivers  []dbdrivers.Driver `json:"drivers,omitempty"`
}

type DatabaseDownload struct {
	AgentID  string `json:"agentId"`
	DriverID string `json:"driverId"`
	Done     int64  `json:"done"`
	Total    int64  `json:"total"`
}
