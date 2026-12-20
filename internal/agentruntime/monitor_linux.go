package agentruntime

import (
	"os"
	"slices"
	"strconv"
	"strings"

	p "build-studio/pkg/agentprotocol"
	"golang.org/x/sys/unix"
)

func collectHost() (*p.HostMetrics, map[string]byteCounters) {
	host := &p.HostMetrics{}
	var info unix.Sysinfo_t
	if unix.Sysinfo(&info) == nil {
		host.UptimeSeconds = uint64(info.Uptime)
		for _, value := range info.Loads {
			host.LoadAverage = append(host.LoadAverage, float64(value)/65536)
		}
	}
	entries, _ := os.ReadDir("/proc")
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err == nil {
			host.Processes++
		}
	}
	dev, _ := os.ReadFile("/proc/net/dev")
	host.Interfaces = parseNetwork(string(dev))
	// 网桥、聚合接口只统计主接口，避免同一批流量在从接口再次计入。
	host.Interfaces = slices.DeleteFunc(host.Interfaces, func(nic p.NetworkInterface) bool {
		_, err := os.Lstat("/sys/class/net/" + nic.Name + "/master")
		return err == nil
	})
	host.Interfaces = host.Interfaces[:min(len(host.Interfaces), 128)]
	mounts, _ := os.ReadFile("/proc/self/mounts")
	for _, mount := range localMounts(string(mounts)) {
		var fs unix.Statfs_t
		if unix.Statfs(mount, &fs) == nil && fs.Blocks > 0 {
			host.Volumes = append(host.Volumes, p.Volume{
				Mount: mount, Total: fs.Blocks * uint64(fs.Bsize), Available: fs.Bavail * uint64(fs.Bsize),
			})
		}
	}

	// 只使用整盘计数，避免重复计入分区、LVM 和 RAID 逻辑卷。
	disks := make(map[string]byteCounters)
	devices, _ := os.ReadDir("/sys/block")
	for _, device := range devices {
		name := device.Name()
		if _, err := os.Stat("/sys/block/" + name + "/device"); err != nil {
			continue
		}
		data, _ := os.ReadFile("/sys/block/" + name + "/stat")
		fields := strings.Fields(string(data))
		if len(fields) >= 7 {
			read, errRead := strconv.ParseUint(fields[2], 10, 64)
			written, errWrite := strconv.ParseUint(fields[6], 10, 64)
			if errRead == nil && errWrite == nil {
				disks[name] = byteCounters{read * 512, written * 512}
			}
		}
	}
	return host, disks
}

func localMounts(mounts string) []string {
	result := []string{"/"}
	seen := make(map[string]bool)
	unescape := strings.NewReplacer("\\040", " ", "\\011", "\t", "\\012", "\n", "\\134", "\\")
	for line := range strings.SplitSeq(mounts, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || !strings.HasPrefix(fields[0], "/dev/") ||
			seen[fields[0]] || fields[2] == "squashfs" || fields[2] == "iso9660" {
			continue
		}
		seen[fields[0]] = true
		if fields[1] != "/" && len(result) < 64 {
			result = append(result, unescape.Replace(fields[1]))
		}
	}
	return result
}

func parseNetwork(dev string) []p.NetworkInterface {
	var result []p.NetworkInterface
	for line := range strings.SplitSeq(dev, "\n") {
		name, rest, _ := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		fields := strings.Fields(rest)
		if name == "" || name == "lo" || len(fields) < 16 {
			continue
		}
		var counters [16]uint64
		valid := true
		for _, i := range []int{0, 2, 3, 8, 10, 11} {
			n, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				valid = false
				break
			}
			counters[i] = n
		}
		if valid {
			result = append(result, p.NetworkInterface{
				Name: name, Received: counters[0], Sent: counters[8],
				Errors: counters[2] + counters[10], Drops: counters[3] + counters[11],
			})
		}
	}
	return result
}
