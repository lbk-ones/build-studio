package agentruntime

import (
	"net"
	"time"
	"unsafe"

	p "build-studio/pkg/agentprotocol"
	"golang.org/x/sys/windows"
)

func collectHost() (*p.HostMetrics, map[string]byteCounters) {
	host := &p.HostMetrics{UptimeSeconds: uint64(windows.DurationSinceBoot() / time.Second)}
	for size := 1024; size <= 1<<20; size *= 2 {
		var used uint32
		if err := windows.EnumProcesses(make([]uint32, size), &used); err != nil {
			break
		}
		if int(used/4) < size {
			host.Processes = int(used / 4)
			break
		}
	}
	drives, _ := windows.GetLogicalDrives()
	for i := 0; i < 26; i++ {
		if drives&(1<<i) == 0 {
			continue
		}
		volume := p.Volume{Mount: string(rune('A'+i)) + ":\\"}
		path, _ := windows.UTF16PtrFromString(volume.Mount)
		if windows.GetDriveType(path) == windows.DRIVE_FIXED &&
			windows.GetDiskFreeSpaceEx(path, &volume.Available, &volume.Total, nil) == nil && volume.Total > 0 {
			host.Volumes = append(host.Volumes, volume)
		}
	}
	// 按 IP 适配器取数，排除同一网卡下重复统计流量的过滤驱动。
	adapters, _ := net.Interfaces()
	for _, adapter := range adapters {
		if adapter.Flags&net.FlagLoopback != 0 || adapter.Flags&net.FlagUp == 0 {
			continue
		}
		nic := windows.MibIfRow2{InterfaceIndex: uint32(adapter.Index)}
		if windows.GetIfEntry2Ex(windows.MibIfTableNormal, &nic) != nil {
			continue
		}
		host.Interfaces = append(host.Interfaces, p.NetworkInterface{
			Name: adapter.Name, Received: nic.InOctets, Sent: nic.OutOctets,
			Errors: nic.InErrors + nic.OutErrors, Drops: nic.InDiscards + nic.OutDiscards,
		})
		if len(host.Interfaces) >= 128 {
			break
		}
	}
	return host, diskCounters()
}

var (
	pdh          = windows.NewLazySystemDLL("pdh.dll")
	openQuery    = pdh.NewProc("PdhOpenQueryW")
	addCounter   = pdh.NewProc("PdhAddEnglishCounterW")
	collectQuery = pdh.NewProc("PdhCollectQueryData")
	rawValue     = pdh.NewProc("PdhGetRawCounterValue")
	closeQuery   = pdh.NewProc("PdhCloseQuery")
)

// 仅读取已有的系统计数器。系统未提供物理盘性能数据时省略速率。
func diskCounters() map[string]byteCounters {
	if addCounter.Find() != nil {
		return nil
	}
	var query uintptr
	if code, _, _ := openQuery.Call(0, 0, uintptr(unsafe.Pointer(&query))); code != 0 {
		return nil
	}
	defer closeQuery.Call(query)
	var counters [2]uintptr
	for i, key := range []string{"Read", "Write"} {
		path, _ := windows.UTF16PtrFromString("\\PhysicalDisk(_Total)\\Disk " + key + " Bytes/sec")
		if code, _, _ := addCounter.Call(query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&counters[i]))); code != 0 {
			return nil
		}
	}
	if code, _, _ := collectQuery.Call(query); code != 0 {
		return nil
	}
	var values [2]uint64
	for i, counter := range counters {
		var raw struct {
			Status        uint32
			Time          windows.Filetime
			_             uint32
			First, Second int64
			Count         uint32
		}
		if code, _, _ := rawValue.Call(counter, 0, uintptr(unsafe.Pointer(&raw))); code != 0 || raw.Status > 1 || raw.First < 0 {
			return nil
		}
		values[i] = uint64(raw.First)
	}
	return map[string]byteCounters{"_Total": {values[0], values[1]}}
}
