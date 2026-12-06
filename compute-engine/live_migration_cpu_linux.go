//go:build linux

package compute

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

type cpuidFeatureWord struct {
	Leaf     uint32  `json:"cpuid-input-eax"`
	Subleaf  *uint32 `json:"cpuid-input-ecx,omitempty"`
	Register string  `json:"cpuid-register"`
	Features uint64  `json:"features"`
}

// QEMU supplies one model for all CPUs created by the q35 launcher. Read the
// realized boot CPU after KVM applied its features and confirm the vCPU count.
func inspectLiveMigrationCPU(m *qmp, vcpus uint) (LiveMigrationCPU, error) {
	var profile LiveMigrationCPU
	var kvm struct{ Enabled bool }
	if err := m.call("query-kvm", &kvm); err != nil {
		return profile, fmt.Errorf("%w: %w", ErrLiveMigrationCPUUnavailable, err)
	}
	if !kvm.Enabled {
		return profile, ErrLiveMigrationCPUUnsupported
	}
	var machineType string
	if err := m.callWith("qom-get", map[string]string{"path": "/machine", "property": "type"}, &machineType); err != nil {
		return profile, fmt.Errorf("%w: %w", ErrLiveMigrationCPUUnavailable, err)
	}
	profile.Machine = strings.TrimSuffix(machineType, "-machine")
	if !migrationMachineType.MatchString(profile.Machine) {
		return profile, ErrLiveMigrationCPUUnsupported
	}
	var cpus []struct {
		Index  uint   `json:"cpu-index"`
		Path   string `json:"qom-path"`
		Target string `json:"target"`
	}
	if err := m.call("query-cpus-fast", &cpus); err != nil {
		return profile, fmt.Errorf("%w: %w", ErrLiveMigrationCPUUnavailable, err)
	}
	var bootCPU string
	for _, cpu := range cpus {
		if cpu.Index == 0 && cpu.Target == "x86_64" {
			bootCPU = cpu.Path
			break
		}
	}
	if uint(len(cpus)) != vcpus || !strings.HasPrefix(bootCPU, "/machine/") {
		return profile, ErrLiveMigrationCPUUnavailable
	}
	get := func(property string, result any) error {
		if err := m.callWith("qom-get", map[string]string{"path": bootCPU, "property": property}, result); err != nil {
			return fmt.Errorf("%w: %w", ErrLiveMigrationCPUUnavailable, err)
		}
		return nil
	}
	var model string
	if err := get("type", &model); err != nil {
		return profile, err
	}
	if model != "qemu64-x86_64-cpu" {
		return profile, ErrLiveMigrationCPUUnsupported
	}
	var identity struct {
		Vendor, ModelID                                  string
		Family, Model, Stepping, Level, XLevel, PhysBits uint32
		Features                                         []cpuidFeatureWord
	}
	var invariantTSC, vmx, svm bool
	for _, property := range []struct {
		name   string
		result any
	}{
		{"vendor", &identity.Vendor}, {"model-id", &identity.ModelID},
		{"family", &identity.Family}, {"model", &identity.Model}, {"stepping", &identity.Stepping},
		{"level", &identity.Level}, {"xlevel", &identity.XLevel}, {"phys-bits", &identity.PhysBits},
		{"feature-words", &identity.Features}, {"tsc-frequency", &profile.TSCFrequency},
		{"invtsc", &invariantTSC}, {"vmx", &vmx}, {"svm", &svm},
	} {
		if err := get(property.name, property.result); err != nil {
			return profile, err
		}
	}
	if invariantTSC || vmx || svm {
		return profile, ErrLiveMigrationCPUUnsupported
	}
	identity.Features = slices.DeleteFunc(identity.Features, func(word cpuidFeatureWord) bool { return word.Features == 0 })
	if len(identity.Features) == 0 || len(identity.Vendor) != 12 {
		return profile, ErrLiveMigrationCPUUnavailable
	}
	slices.SortFunc(identity.Features, compareFeatureWord)
	data, err := json.Marshal(identity)
	if err != nil {
		return profile, err
	}
	digest := sha256.Sum256(data)
	profile.Fingerprint = hex.EncodeToString(digest[:])
	if !profile.Valid() {
		return LiveMigrationCPU{}, ErrLiveMigrationCPUUnavailable
	}
	return profile, nil
}

func compareFeatureWord(a, b cpuidFeatureWord) int {
	if order := cmp.Compare(a.Leaf, b.Leaf); order != 0 {
		return order
	}
	subleaf := func(value *uint32) int64 {
		if value == nil {
			return -1
		}
		return int64(*value)
	}
	if order := cmp.Compare(subleaf(a.Subleaf), subleaf(b.Subleaf)); order != 0 {
		return order
	}
	return cmp.Or(cmp.Compare(a.Register, b.Register), cmp.Compare(a.Features, b.Features))
}

// Probe the destination with the same machine and CPU options as the real
// receiver. The paused process has no disks, network interfaces or guest code.
func verifyLiveMigrationCPU(ctx context.Context, d Definition, expected LiveMigrationCPU) error {
	if !expected.Valid() || d.NestedVirtualization {
		return ErrLiveMigrationCPUUnsupported
	}
	observed, err := probeLiveMigrationCPU(ctx, d, expected.Machine, "kvm", expected.qemuOptions())
	if err != nil {
		return err
	}
	return compareLiveMigrationCPU(observed, expected)
}

func probeLiveMigrationCPU(ctx context.Context, d Definition, machine, acceleration, cpuOptions string) (LiveMigrationCPU, error) {
	var profile LiveMigrationCPU
	path, err := os.MkdirTemp("/run", "bbhyper-migration-cpu-")
	if err != nil {
		return profile, fmt.Errorf("%w: %w", ErrLiveMigrationCPUUnavailable, err)
	}
	defer os.RemoveAll(path)
	socket := filepath.Join(path, "qmp.sock")
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	command := qemuCommand(probe, []string{
		"-no-user-config", "-machine", machine, "-accel", acceleration, "-cpu", cpuOptions,
		"-smp", d.CPUTopology.qemuSMP(d.VCPUs), "-m", "64M", "-nodefaults", "-display", "none", "-monitor", "none",
		"-serial", "none", "-nic", "none", "-S", "-qmp", "unix:" + socket + ",server=on,wait=off",
	})
	command.Stdout, command.Stderr = nil, nil
	if err := command.Start(); err != nil {
		return profile, fmt.Errorf("%w: %w", ErrLiveMigrationCPUUnavailable, err)
	}
	exited := make(chan struct{})
	go func() {
		_ = command.Wait()
		close(exited)
	}()
	defer func() {
		cancel()
		<-exited
	}()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-probe.Done():
			return profile, fmt.Errorf("%w: %w", ErrLiveMigrationCPUUnavailable, probe.Err())
		case <-exited:
			return profile, ErrLiveMigrationCPUMismatch
		case <-ticker.C:
			err := withMonitor(probe, socket, func(m *qmp) error {
				var err error
				profile, err = inspectLiveMigrationCPU(m, d.VCPUs)
				return err
			})
			if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
				return profile, err
			}
		}
	}
}

func matchLiveMigrationCPU(ctx context.Context, socket, group string, vcpus uint, expected LiveMigrationCPU) error {
	return withMonitor(ctx, socket, func(m *qmp) error {
		if _, err := liveMigrationMonitorPID(m, group); err != nil {
			return err
		}
		observed, err := inspectLiveMigrationCPU(m, vcpus)
		if err != nil {
			return err
		}
		return compareLiveMigrationCPU(observed, expected)
	})
}

func compareLiveMigrationCPU(observed, expected LiveMigrationCPU) error {
	if observed != expected {
		return ErrLiveMigrationCPUMismatch
	}
	return nil
}
