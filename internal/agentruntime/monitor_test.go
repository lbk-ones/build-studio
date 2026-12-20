package agentruntime

import (
	"runtime"
	"testing"
	"time"

	p "build-studio/pkg/agentprotocol"
)

func TestHostThroughput(t *testing.T) {
	old := map[string]byteCounters{"a": {10, 15}, "b": {20, 10}, "reset": {50, 60}, "gone": {1000, 1000}}
	current := map[string]byteCounters{"a": {14, 17}, "b": {24, 18}, "reset": {1, 1000}, "new": {1000, 1000}}
	got := throughput(old, current, 2)
	if got == nil || got.In != 4 || got.Out != 5 {
		t.Fatalf("bad rate: %+v", got)
	}
	if throughput(nil, current, 1) != nil || throughput(old, current, 0) != nil {
		t.Fatal("reported rates without a baseline")
	}
	if idle := throughput(old, old, 5); idle == nil || *idle != (p.Throughput{}) {
		t.Fatal("idle counters should report zero")
	}
}

func TestHostHeartbeatWithoutShell(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("no extended host statistics")
	}
	peer := connectPeer(t, false, false, nil, 1)
	for range 3 {
		h, err := p.Decode[p.Health](peer.read(t, p.Heartbeat))
		if err != nil || h.Resources.DiskTotal == 0 || h.Resources.CPUUsage < 0 || h.Resources.CPUUsage > 100 || h.MaxConcurrency != 1 {
			t.Fatalf("invalid heartbeat: %+v, %v", h, err)
		}
		if h.Host != nil && h.Host.Processes > 0 && h.Host.UptimeSeconds > 0 {
			return
		}
	}
	t.Fatal("no extended metrics received")
}

func TestHostCollection(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("no extended host statistics")
	}
	var monitor hostMonitor
	start := monitor.start()
	<-start.ready
	host := start.host
	if host == nil || host.Processes <= 0 || host.UptimeSeconds == 0 {
		t.Fatalf("invalid host snapshot: %+v", host)
	}
	for _, volume := range host.Volumes {
		if volume.Total == 0 || volume.Available > volume.Total || volume.Mount == "" {
			t.Errorf("invalid volume: %+v", volume)
		}
	}
	t.Logf("elapsed=%s, processes=%d, uptime=%ds, volumes=%d, NICs=%d, disk counters=%v",
		time.Since(start.started), host.Processes, host.UptimeSeconds, len(host.Volumes), len(host.Interfaces), start.disks)
	resources := (&Runtime{work: t.TempDir()}).resources()
	if resources.DiskTotal == 0 || resources.DiskTotal < resources.DiskAvailable || resources.MemoryTotal == 0 {
		t.Fatalf("invalid resources: %+v", resources)
	}
}
