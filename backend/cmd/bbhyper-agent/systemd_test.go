package main

import (
	"testing"
	"time"
)

func TestWatchdogIntervalUsesOnlyTheAuthorizedProcess(t *testing.T) {
	for _, trial := range []struct {
		name string
		usec string
		pid  string
		want time.Duration
		fail bool
	}{
		{name: "disabled"},
		{name: "systemd default target", usec: "30000000", want: 30 * time.Second},
		{name: "this process", usec: "30000000", pid: "41", want: 30 * time.Second},
		{name: "another process", usec: "30000000", pid: "42"},
		{name: "bad PID", usec: "30000000", pid: "0", fail: true},
		{name: "zero interval", usec: "0", fail: true},
		{name: "duration overflow", usec: "9223372036854776", fail: true},
	} {
		t.Run(trial.name, func(t *testing.T) {
			got, err := watchdogInterval(trial.usec, trial.pid, 41)
			if got != trial.want || (err != nil) != trial.fail {
				t.Fatalf("watchdog interval = %s, error = %v", got, err)
			}
		})
	}
}
