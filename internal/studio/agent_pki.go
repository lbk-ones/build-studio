package studio

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"build-studio/internal/agentwire"
)

type agentCA struct {
	cert *x509.Certificate
	key  ed25519.PrivateKey
	pem  []byte
}

func agentCertificate() *x509.Certificate {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		panic(err)
	}
	return &x509.Certificate{
		SerialNumber: serial, NotBefore: time.Now().Add(-5 * time.Minute),
		KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true,
	}
}

func loadAgentCA(dir string) (agentCA, error) {
	var ca agentCA
	if err := os.MkdirAll(dir, 0700); err != nil {
		return ca, err
	}
	path := filepath.Join(dir, "ca.pem")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		public, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return ca, err
		}
		cert := agentCertificate()
		cert.Subject.CommonName = "BuildStudio Agent CA"
		cert.NotAfter = time.Now().AddDate(10, 0, 0)
		cert.IsCA = true
		cert.KeyUsage |= x509.KeyUsageCertSign
		der, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
		if err != nil {
			return ca, err
		}
		key, err := x509.MarshalPKCS8PrivateKey(private)
		if err != nil {
			return ca, err
		}
		data = append(certPEM(der), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})...)
		if err := agentwire.AtomicWrite(path, data); err != nil {
			return ca, err
		}
	} else if err != nil {
		return ca, err
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return ca, fmt.Errorf("Agent CA certificate missing")
	}
	ca.cert, err = x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ca, err
	}
	ca.pem = pem.EncodeToMemory(block)
	keyBlock, _ := pem.Decode(rest)
	if keyBlock == nil || keyBlock.Type != "PRIVATE KEY" {
		return ca, fmt.Errorf("Agent CA private key missing")
	}
	key, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		return ca, err
	}
	var ok bool
	ca.key, ok = key.(ed25519.PrivateKey)
	if !ok || !ca.key.Public().(ed25519.PublicKey).Equal(ca.cert.PublicKey) {
		return ca, fmt.Errorf("Agent CA key does not match certificate")
	}
	if err := agentwire.AtomicWrite(filepath.Join(dir, "ca.crt"), ca.pem); err != nil {
		return ca, err
	}
	return ca, nil
}

func (ca agentCA) serverTLS(host string) (*tls.Config, error) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	cert := agentCertificate()
	cert.NotAfter = minTime(time.Now().AddDate(1, 0, 0), ca.cert.NotAfter)
	cert.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	if ip := net.ParseIP(host); ip != nil {
		cert.IPAddresses = []net.IP{ip}
	} else {
		cert.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, ca.cert, public, ca.key)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca.cert)
	return &tls.Config{
		MinVersion: tls.VersionTLS13, ClientAuth: tls.VerifyClientCertIfGiven, ClientCAs: roots,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}},
	}, nil
}

func (ca agentCA) issueClient(agentID string, public ed25519.PublicKey) (string, time.Time, error) {
	cert := agentCertificate()
	cert.Subject = pkix.Name{CommonName: agentID}
	cert.NotAfter = minTime(time.Now().AddDate(1, 0, 0), ca.cert.NotAfter)
	cert.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	der, err := x509.CreateCertificate(rand.Reader, cert, ca.cert, public, ca.key)
	if err != nil {
		return "", time.Time{}, err
	}
	return string(certPEM(der)), cert.NotAfter, nil
}

func certPEM(data []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: data})
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
