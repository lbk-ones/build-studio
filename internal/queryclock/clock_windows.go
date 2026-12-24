// Package queryclock measures local query durations, never cross-host timestamps.
package queryclock

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows interrupt time used by time.Since can tick more slowly than
// an entire cached query. Use the performance counter for these spans.
var kernel = windows.NewLazySystemDLL("kernel32.dll")
var counter = kernel.NewProc("QueryPerformanceCounter")
var frequency = read(kernel.NewProc("QueryPerformanceFrequency"))

func read(proc *windows.LazyProc) int64 {
	var ticks int64
	proc.Call(uintptr(unsafe.Pointer(&ticks)))
	return ticks
}

func Now() int64 { return read(counter) }

func Since(start int64) time.Duration {
	elapsed := Now() - start
	return time.Duration(elapsed/frequency)*time.Second + time.Duration(elapsed%frequency)*time.Second/time.Duration(frequency)
}
