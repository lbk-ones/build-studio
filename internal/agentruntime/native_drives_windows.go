package agentruntime

import (
	p "build-studio/pkg/agentprotocol"
	"golang.org/x/sys/windows"
)

// Query only the drive mask. Probing each volume here could stall navigation
// when a removable disk or mapped network drive is unavailable.
func nativeDrives() (reply p.FileReply, err error) {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return reply, err
	}
	for i := range 26 {
		if mask&(1<<i) != 0 {
			reply.Entries = append(reply.Entries, p.FileEntry{Name: string(rune('A'+i)) + ":", Directory: true})
		}
	}
	return reply, nil
}
