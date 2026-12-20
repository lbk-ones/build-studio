//go:build !windows

package agentruntime

import (
	"errors"

	p "build-studio/pkg/agentprotocol"
)

func nativeDrives() (p.FileReply, error) {
	return p.FileReply{}, errors.ErrUnsupported
}
