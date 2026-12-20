package agentruntime

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	p "build-studio/pkg/agentprotocol"
	"golang.org/x/sys/unix"
)

func collectHost() (*p.HostMetrics, map[string]byteCounters) { return nil, nil }

func memoryStats() (total, available uint64) {
	total, _ = unix.SysctlUint64("hw.memsize")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	data, _ := exec.CommandContext(ctx, "/usr/bin/vm_stat").Output()
	for _, line := range strings.Split(string(data), "\n") {
		name, count, _ := strings.Cut(line, ":")
		switch name {
		case "Pages free", "Pages inactive", "Pages speculative":
			pages, _ := strconv.ParseUint(strings.Trim(strings.TrimSpace(count), "."), 10, 64)
			available += pages * uint64(os.Getpagesize())
		}
	}
	return
}

func cpuCounters() (total, idle uint64) {
	values, err := unix.SysctlRaw("kern.cp_time")
	if err != nil || len(values) != 40 {
		return 0, 0
	}
	for i := 0; i < 5; i++ {
		var n uint64
		for j := 0; j < 8; j++ {
			n |= uint64(values[i*8+j]) << (8 * j)
		}
		total += n
		if i == 4 {
			idle = n
		}
	}
	return
}
