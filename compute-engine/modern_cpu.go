package compute

import (
	"errors"
	"fmt"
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
	return checkCPUFeatures(string(cpu), true) == nil
}

// Check every online processor, including slower members of mixed CPU sets.
func checkCPUFeatures(cpu string, modern bool) error {
	required := []string{"lm", "sse2", "cx8", "cmov", "fxsr"}
	if modern {
		required = append(required, "sse4_2", "popcnt")
	}
	count := 0
	for line := range strings.SplitSeq(cpu, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(key) != "flags" {
			continue
		}
		flags := strings.Fields(value)
		for _, feature := range required {
			if !slices.Contains(flags, feature) {
				return fmt.Errorf("CPU %d missing %s", count, feature)
			}
		}
		count++
	}
	if count == 0 {
		return errors.New("no online CPU flags")
	}
	return nil
}

func requireModernCPU() error {
	cpu, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return err
	}
	if err = checkCPUFeatures(string(cpu), true); err != nil {
		return fmt.Errorf("%w: %v", ErrModernCPUUnavailable, err)
	}
	return nil
}
