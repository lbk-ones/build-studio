//go:build !windows

package studio

import "os"

func newCertificateDirectory(parent string) (string, error) {
	return os.MkdirTemp(parent, "agent-tls-")
}
