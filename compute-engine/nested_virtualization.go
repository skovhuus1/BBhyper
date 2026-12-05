package compute

import (
	"os"
	"runtime"
	"slices"
	"strings"
)

type NestedVirtualizationStatus string

const (
	NestedReady    NestedVirtualizationStatus = "ready"
	NestedNoKVM    NestedVirtualizationStatus = "kvm_unavailable"
	NestedNoCPU    NestedVirtualizationStatus = "cpu_unavailable"
	NestedDisabled NestedVirtualizationStatus = "module_disabled"
)

func (status NestedVirtualizationStatus) Valid() bool {
	switch status {
	case "", NestedReady, NestedNoKVM, NestedNoCPU, NestedDisabled:
		return true
	default:
		return false
	}
}

func (status NestedVirtualizationStatus) ErrorCode() string {
	switch status {
	case NestedReady:
		return ""
	case NestedNoKVM, NestedNoCPU, NestedDisabled:
		return "vm_nested_" + string(status)
	default:
		return "vm_nested_unavailable"
	}
}

type NestedVirtualizationError struct{ Status NestedVirtualizationStatus }

func (err NestedVirtualizationError) Error() string { return err.Status.ErrorCode() }

func (d Definition) checkNestedVirtualization() error {
	if d.NestedVirtualization {
		if status := VMSupportedNestedVirtualization(); status != NestedReady {
			return NestedVirtualizationError{Status: status}
		}
	}
	return nil
}

func VMSupportedNestedVirtualization() NestedVirtualizationStatus {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return NestedNoCPU
	}
	device, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return NestedNoKVM
	}
	info, err := device.Stat()
	device.Close()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return NestedNoKVM
	}
	cpu, _ := os.ReadFile("/proc/cpuinfo")
	return nestedCPUStatus(string(cpu), os.ReadFile)
}

func nestedCPUStatus(cpu string, read func(string) ([]byte, error)) NestedVirtualizationStatus {
	for line := range strings.SplitSeq(cpu, "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found || strings.TrimSpace(key) != "flags" {
			continue
		}
		flags := strings.Fields(value)
		var module string
		switch {
		case slices.Contains(flags, "vmx"):
			module = "kvm_intel"
		case slices.Contains(flags, "svm"):
			module = "kvm_amd"
		default:
			return NestedNoCPU
		}
		config, err := read("/sys/module/" + module + "/parameters/nested")
		switch strings.ToUpper(strings.TrimSpace(string(config))) {
		case "1", "Y":
			if err == nil {
				return NestedReady
			}
		}
		return NestedDisabled
	}
	return NestedNoCPU
}
