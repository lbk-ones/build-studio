package agentruntime

import (
	"context"
	"sync"
	"time"

	p "build-studio/pkg/agentprotocol"
)

type byteCounters struct{ in, out uint64 }

type hostSample struct {
	started time.Time
	ready   chan struct{}
	host    *p.HostMetrics
	disks   map[string]byteCounters
}

type hostMonitor struct {
	mu     sync.Mutex
	latest *hostSample
}

// 多个控制端共享同一轮系统调用。即使某个卷卡住也最多保留一个采集任务。
func (m *hostMonitor) start() *hostSample {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.latest; s != nil {
		select {
		case <-s.ready:
			if time.Since(s.started) < 500*time.Millisecond {
				return s
			}
		default:
			return s
		}
	}
	s := &hostSample{started: time.Now(), ready: make(chan struct{})}
	m.latest = s
	go func() {
		defer close(s.ready)
		s.host, s.disks = collectHost()
		// 超时的调用可能在设备恢复后才返回，不能作为下一次差分的基准。
		if time.Since(s.started) > 2*time.Second {
			s.host, s.disks = nil, nil
		}
	}()
	return s
}

func (s *hostSample) metrics(ctx context.Context, previous *hostSample) *p.HostMetrics {
	select {
	case <-ctx.Done():
		return nil
	case <-time.After(2 * time.Second):
		return nil
	case <-s.ready:
	}
	if s.host == nil || time.Since(s.started) > 2*time.Second {
		return nil
	}
	result := *s.host
	// start 只在上一轮结束后创建新采样，ready 关闭后快照只读。
	if previous != nil && previous != s && previous.host != nil {
		seconds := s.started.Sub(previous.started).Seconds()
		result.Network = throughput(networkCounters(previous.host), networkCounters(s.host), seconds)
		result.DiskIO = throughput(previous.disks, s.disks, seconds)
	}
	return &result
}

func networkCounters(h *p.HostMetrics) map[string]byteCounters {
	counters := make(map[string]byteCounters, len(h.Interfaces))
	for _, nic := range h.Interfaces {
		counters[nic.Name] = byteCounters{nic.Received, nic.Sent}
	}
	return counters
}

// 插拔、计数器回绕或重置时跳过对应设备，避免误报速率尖峰。
func throughput(previous, current map[string]byteCounters, seconds float64) *p.Throughput {
	if seconds <= 0 {
		return nil
	}
	var result *p.Throughput
	for key, n := range current {
		old, ok := previous[key]
		if !ok || n.in < old.in || n.out < old.out {
			continue
		}
		if result == nil {
			result = &p.Throughput{}
		}
		result.In += float64(n.in-old.in) / seconds
		result.Out += float64(n.out-old.out) / seconds
	}
	return result
}
