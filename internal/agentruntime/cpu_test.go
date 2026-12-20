package agentruntime

import "testing"

func TestHeartbeatCPUIndependentIntervals(t *testing.T) {
	var first, second cpuSample
	if _, valid := first.update(100, 50); valid {
		t.Fatal("first sample has no baseline")
	}
	second.update(180, 70)
	r := &Runtime{work: t.TempDir(), cpuUsage: 12.5}
	if got := r.resources().CPUUsage; got != 12.5 {
		t.Fatalf("resource check did not preserve the cached CPU usage: %v", got)
	}
	if got, valid := first.update(200, 90); !valid || got != 60 {
		t.Fatalf("first heartbeat should measure 100 ticks: %v, %v", got, valid)
	}
	if got, valid := second.update(200, 90); !valid || got != 0 {
		t.Fatalf("second heartbeat should measure 20 idle ticks: %v, %v", got, valid)
	}
}

func TestHeartbeatCPUCounterReset(t *testing.T) {
	sample := cpuSample{100, 60}
	if _, valid := sample.update(0, 0); valid {
		t.Fatal("reported CPU usage after a failed read")
	}
	if got, valid := sample.update(150, 60); !valid || got != 100 {
		t.Fatalf("lost the baseline after a failed read: %v, %v", got, valid)
	}
	if _, valid := sample.update(10, 5); valid {
		t.Fatal("reported CPU usage across a counter reset")
	}
	if got, valid := sample.update(20, 10); !valid || got != 50 {
		t.Fatalf("failed to recover from a counter reset: %v, %v", got, valid)
	}
	if _, valid := sample.update(25, 20); valid {
		t.Fatal("accepted an idle delta greater than the total delta")
	}
}
