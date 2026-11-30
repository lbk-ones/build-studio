package agentruntime

import (
	"os"
	"strconv"
	"strings"
)

func memoryStats() (total, available uint64) {
	data, _ := os.ReadFile("/proc/meminfo")
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		value, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			total = value * 1024
		case "MemAvailable:":
			available = value * 1024
		}
	}
	return
}

func cpuCounters() (total, idle uint64) {
	data, _ := os.ReadFile("/proc/stat")
	line, _, _ := strings.Cut(string(data), "\n")
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0
	}
	for i, raw := range fields[1:min(9, len(fields))] {
		value, _ := strconv.ParseUint(raw, 10, 64)
		total += value
		if i == 3 || i == 4 {
			idle += value
		}
	}
	return
}
