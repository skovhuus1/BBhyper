package compute

import (
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
)

var ErrModernCPUUnavailable = errors.New("the host CPU does not support SSE4.2 and POPCNT")

func VMModernCPUAvailable() bool {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return false
	}
	cpu, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(string(cpu), "\n") {
		key, value, found := strings.Cut(line, ":")
		if found && strings.TrimSpace(key) == "flags" {
			flags := strings.Fields(value)
			return slices.Contains(flags, "sse4_2") && slices.Contains(flags, "popcnt")
		}
	}
	return false
}
