package agentwire

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	p "build-studio/pkg/agentprotocol"
)

// GenerateControllerCertificate 为一个控制端身份生成独立密钥。只将第一项写入 Agent 配置。
func GenerateControllerCertificate(id string) (string, []byte, error) {
	if !p.ValidID(id) {
		return "", nil, fmt.Errorf("无效的控制端 ID")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", nil, err
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		Subject:               pkix.Name{CommonName: id},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(3, 0, 0),
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return "", nil, err
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", nil, err
	}
	defer clear(private)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), nil
}

var ErrControllerCertificateExpired = errors.New("client certificate expired")

// ParseControllerCertificate 只接受绑定到本 ID 的单张客户端叶证书，不能将 CA 当作控制端。
func ParseControllerCertificate(id, value string) (*x509.Certificate, error) {
	cert, err := ControllerBinding(id, value)
	if err != nil {
		return nil, err
	}
	if time.Now().After(cert.NotAfter) {
		return nil, ErrControllerCertificateExpired
	}
	return cert, nil
}

// ControllerBinding 读取配置中的绑定，包括已过期的历史证书。禁止直接用作认证结果。
func ControllerBinding(id, value string) (*x509.Certificate, error) {
	value = strings.TrimSpace(value)
	block, rest := pem.Decode([]byte(value))
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 ||
		!strings.HasPrefix(value, "-----BEGIN CERTIFICATE-----") || strings.Count(value, "-----BEGIN ") != 1 {
		return nil, fmt.Errorf("expected a single PEM client certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || cert.Subject.CommonName != id || cert.IsCA ||
		cert.KeyUsage&x509.KeyUsageDigitalSignature == 0 ||
		len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		return nil, fmt.Errorf("expected a client authentication certificate for this controller ID")
	}
	if time.Now().Before(cert.NotBefore) {
		return nil, fmt.Errorf("client certificate not yet valid")
	}
	return cert, nil
}
