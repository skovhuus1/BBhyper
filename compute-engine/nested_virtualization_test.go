package compute

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestNestedVirtualizationRequiresConsistentCPUFlags(t *testing.T) {
	for _, tt := range []struct {
		second string
		want   NestedVirtualizationStatus
	}{
		{"vmx fpu", NestedReady}, {"fpu", NestedNoCPU}, {"svm", NestedNoCPU}, {"", NestedNoCPU},
	} {
		reads := 0
		status := nestedCPUStatus("processor: 0\nflags: vmx\nprocessor: 1\nflags: "+tt.second, func(string) ([]byte, error) { reads++; return []byte("Y"), nil })
		if status != tt.want || reads > 1 || (status != NestedReady && reads != 0) {
			t.Fatalf("flags %q: got %s with %d module reads", tt.second, status, reads)
		}
	}
}

func TestNestedVirtualizationHostAndQEMUArguments(t *testing.T) {
	for _, host := range []struct {
		flags, module, config string
		status                NestedVirtualizationStatus
	}{
		{"vmx fpu", "kvm_intel", "Y\n", NestedReady},
		{"fpu svm", "kvm_amd", "1\n", NestedReady},
		{"svm fpu", "kvm_amd", "0\n", NestedDisabled},
		{"vmx fpu", "kvm_intel", "", NestedDisabled},
		{"fpu svml", "", "", NestedNoCPU},
	} {
		read := func(path string) ([]byte, error) {
			t.Helper()
			if host.module == "" || path != "/sys/module/"+host.module+"/parameters/nested" {
				t.Fatalf("unexpected KVM module lookup %s", path)
			}
			if host.config == "" {
				return nil, os.ErrNotExist
			}
			return []byte(host.config), nil
		}
		if got := nestedCPUStatus("processor: 0\nflags   : "+host.flags+"\n", read); got != host.status {
			t.Fatalf("flags %q nested status = %s, expected %s", host.flags, got, host.status)
		}
	}
	dir := t.TempDir()
	vm := Definition{Version: Version, ID: NewID(), Name: "Nested guest", VCPUs: 1, MemoryMiB: 384, DiskGiB: 1}
	disk, monitor := filepath.Join(dir, "disk.qcow2"), filepath.Join(dir, "qmp.sock")
	args, err := qemuArguments(vm, disk, monitor, "", "kvm")
	index := slices.Index(args, "-cpu")
	if err != nil || index < 0 || args[index+1] != "qemu64,vmx=off,svm=off" {
		t.Fatalf("default KVM profile must mask VMX and SVM: %v, %v", args, err)
	}
	args, err = qemuArguments(vm, disk, monitor, "", "tcg")
	if err != nil || slices.Contains(args, "-cpu") {
		t.Fatalf("QEMU's software CPU profile changed: %v, %v", args, err)
	}
	vm.NestedVirtualization = true
	args, err = qemuArguments(vm, disk, monitor, "", "kvm")
	index = slices.Index(args, "-cpu")
	if err != nil || index < 0 || args[index+1] != "host" {
		t.Fatalf("nested QEMU CPU = %v, %v", args, err)
	}
	_, err = qemuArguments(vm, disk, monitor, "", "tcg")
	var nested NestedVirtualizationError
	if !errors.As(err, &nested) || nested.Status != NestedNoKVM {
		t.Fatalf("nested software emulation was not rejected: %v", err)
	}
}
