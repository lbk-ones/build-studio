package agentruntime

import (
	"fmt"
	"os"
	"runtime"
	"unsafe"

	p "build-studio/pkg/agentprotocol"
	"golang.org/x/sys/windows"
)

func lockRoot(path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	var overlap windows.Overlapped
	handle := windows.Handle(file.Fd())
	if err := windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlap); err != nil {
		file.Close()
		return nil, fmt.Errorf("Agent data directory already in use: %w", err)
	}
	return func() { _ = file.Close() }, nil
}

var agentKernel = windows.NewLazySystemDLL("kernel32.dll")
var agentMemoryStatus = agentKernel.NewProc("GlobalMemoryStatusEx")
var agentCPUTime = agentKernel.NewProc("GetSystemTimes")

type memoryStatus struct {
	length, load                                                                                  uint32
	total, available, totalPage, availablePage, totalVirtual, availableVirtual, availableExtended uint64
}

func (r *Runtime) resources() p.Resources {
	resources := p.Resources{CPUCount: runtime.NumCPU()}
	dir, err := windows.UTF16PtrFromString(r.work)
	if err == nil {
		_ = windows.GetDiskFreeSpaceEx(dir, &resources.DiskAvailable, nil, nil)
	}
	var memory memoryStatus
	memory.length = uint32(unsafe.Sizeof(memory))
	if ok, _, _ := agentMemoryStatus.Call(uintptr(unsafe.Pointer(&memory))); ok != 0 {
		resources.MemoryTotal, resources.MemoryAvailable = memory.total, memory.available
	}
	var idle, kernel, user uint64
	if ok, _, _ := agentCPUTime.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); ok != 0 {
		total := kernel + user
		r.mu.Lock()
		if r.cpuTotal > 0 && total > r.cpuTotal && idle >= r.cpuIdle && idle-r.cpuIdle <= total-r.cpuTotal {
			r.cpuUsage = 100 * float64(total-r.cpuTotal-(idle-r.cpuIdle)) / float64(total-r.cpuTotal)
		}
		r.cpuTotal, r.cpuIdle = total, idle
		resources.CPUUsage = r.cpuUsage
		r.mu.Unlock()
	}
	return resources
}
