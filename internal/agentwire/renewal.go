package agentwire

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"net"
	"slices"
	"time"
)

const (
	RenewalWindow   = 30 * 24 * time.Hour
	RenewalInterval = 6 * time.Hour
	RenewalPath     = "/agent/v1/certificate"
)

// 仅管理 BuildStudio 格式的自签名终端证书。外部 CA、证书链、其他用途由原签发者管理。
func Renewable(c *x509.Certificate, usage x509.ExtKeyUsage) bool {
	if c == nil || c.IsCA || !c.BasicConstraintsValid || c.KeyUsage != x509.KeyUsageDigitalSignature ||
		len(c.ExtKeyUsage) != 1 || c.ExtKeyUsage[0] != usage || len(c.UnknownExtKeyUsage) != 0 ||
		c.Subject.CommonName == "" || len(c.Subject.Names) != 1 || !bytes.Equal(c.RawSubject, c.RawIssuer) ||
		len(c.URIs)+len(c.EmailAddresses)+len(c.UnhandledCriticalExtensions) != 0 {
		return false
	}
	key, ok := c.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() || c.SignatureAlgorithm != x509.ECDSAWithSHA256 ||
		c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature) != nil {
		return false
	}
	switch usage {
	case x509.ExtKeyUsageServerAuth:
		return len(c.DNSNames)+len(c.IPAddresses) == 1 && c.VerifyHostname(c.Subject.CommonName) == nil
	case x509.ExtKeyUsageClientAuth:
		return len(c.DNSNames)+len(c.IPAddresses) == 0
	}
	return false
}

// ValidRenewal 只允许原密钥签署的同一身份续期。旧证书可作为历史绑定，永远不放行过期的对端。
func ValidRenewal(old, next *x509.Certificate, usage x509.ExtKeyUsage) bool {
	if !Renewable(old, usage) || !Renewable(next, usage) ||
		!bytes.Equal(old.RawSubjectPublicKeyInfo, next.RawSubjectPublicKeyInfo) ||
		!bytes.Equal(old.RawSubject, next.RawSubject) || !slices.Equal(old.DNSNames, next.DNSNames) ||
		!slices.EqualFunc(old.IPAddresses, next.IPAddresses, func(a, b net.IP) bool { return a.Equal(b) }) {
		return false
	}
	now := time.Now()
	years := 1
	if usage == x509.ExtKeyUsageClientAuth {
		years = 3
	}
	return !now.Before(next.NotBefore) && now.Before(next.NotAfter) && next.NotAfter.After(old.NotAfter) &&
		!next.NotBefore.Before(old.NotAfter.Add(-RenewalWindow-10*time.Minute)) &&
		!next.NotAfter.After(next.NotBefore.AddDate(years, 0, 0).Add(10*time.Minute))
}

func RenewCertificate(pair tls.Certificate, usage x509.ExtKeyUsage) (tls.Certificate, error) {
	c := pair.Leaf
	key, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if len(pair.Certificate) != 1 || !ok || !Renewable(c, usage) || !key.PublicKey.Equal(c.PublicKey) {
		return tls.Certificate{}, errors.New("unsupported self-signed certificate")
	}
	now := time.Now().UTC()
	years := 1
	if usage == x509.ExtKeyUsageClientAuth {
		years = 3
	}
	template := &x509.Certificate{
		Subject: pkix.Name{CommonName: c.Subject.CommonName}, DNSNames: c.DNSNames, IPAddresses: c.IPAddresses,
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(years, 0, 0),
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil || !ValidRenewal(c, leaf, usage) {
		return tls.Certificate{}, errors.New("certificate outside renewal window")
	}
	return tls.Certificate{Certificate: [][]byte{der}, Leaf: leaf, PrivateKey: key}, nil
}

func CertificatePEM(cert *x509.Certificate) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
}
