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

func (r *Runtime) resources() p.Resources {
	resources := p.Resources{CPUCount: runtime.NumCPU()}
	var space unix.Statfs_t
	if unix.Statfs(r.work, &space) == nil {
		resources.DiskAvailable = uint64(space.Bavail) * uint64(space.Bsize)
	}
	resources.MemoryTotal, resources.MemoryAvailable = memoryStats()
	total, idle := cpuCounters()
	r.mu.Lock()
	if total > r.cpuTotal && idle >= r.cpuIdle {
		delta := total - r.cpuTotal
		if r.cpuTotal > 0 && idle-r.cpuIdle <= delta {
			r.cpuUsage = 100 * float64(delta-(idle-r.cpuIdle)) / float64(delta)
		}
	}
	r.cpuTotal, r.cpuIdle = total, idle
	resources.CPUUsage = r.cpuUsage
	r.mu.Unlock()
	return resources
}
