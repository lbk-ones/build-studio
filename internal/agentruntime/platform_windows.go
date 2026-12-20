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

func (r *Runtime) resourcesWithCPU(usage float64) p.Resources {
	resources := p.Resources{CPUCount: runtime.NumCPU(), CPUUsage: usage}
	dir, err := windows.UTF16PtrFromString(r.work)
	if err == nil {
		_ = windows.GetDiskFreeSpaceEx(dir, &resources.DiskAvailable, &resources.DiskTotal, nil)
	}
	var memory memoryStatus
	memory.length = uint32(unsafe.Sizeof(memory))
	if ok, _, _ := agentMemoryStatus.Call(uintptr(unsafe.Pointer(&memory))); ok != 0 {
		resources.MemoryTotal, resources.MemoryAvailable = memory.total, memory.available
	}
	return resources
}

func cpuCounters() (total, idle uint64) {
	var kernel, user uint64
	if ok, _, _ := agentCPUTime.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); ok != 0 {
		return kernel + user, idle
	}
	return 0, 0
}
