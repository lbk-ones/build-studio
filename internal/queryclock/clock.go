//go:build !windows

// Package queryclock measures local query durations, never cross-host timestamps.
package queryclock

import "time"

func Now() time.Time                      { return time.Now() }
func Since(start time.Time) time.Duration { return time.Since(start) }
