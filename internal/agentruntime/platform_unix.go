//go:build linux || darwin

package agentruntime

import (
	"fmt"
	"os"
	"runtime"

	p "build-studio/pkg/agentprotocol"
	"golang.org/x/sys/unix"
)

func lockRoot(path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		file.Close()
		return nil, fmt.Errorf("Agent data directory already in use: %w", err)
	}
	return func() { _ = file.Close() }, nil
}

func (r *Runtime) resourcesWithCPU(usage float64) p.Resources {
	resources := p.Resources{CPUCount: runtime.NumCPU(), CPUUsage: usage}
	var space unix.Statfs_t
	if unix.Statfs(r.work, &space) == nil {
		resources.DiskAvailable = uint64(space.Bavail) * uint64(space.Bsize)
		resources.DiskTotal = uint64(space.Blocks) * uint64(space.Bsize)
	}
	resources.MemoryTotal, resources.MemoryAvailable = memoryStats()
	return resources
}
