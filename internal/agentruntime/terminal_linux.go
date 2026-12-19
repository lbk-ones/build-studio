package agentruntime

import (
	"fmt"

	"golang.org/x/sys/unix"
)

const defaultInteractiveShell = "/bin/bash"

func terminalSlaveName(fd int) (string, error) {
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		return "", err
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		return "", err
	}
	return fmt.Sprintf("/dev/pts/%d", n), nil
}
