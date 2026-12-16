package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	CPUPolicyExitCode = 78
	MaxCPUWeight      = 10000
)

var ErrVMCPUPolicyUnavailable = errors.New("the host could not enforce the VM CPU resource policy")

type CPUPolicy struct {
	Weight       uint16 `json:"weight"`
	QuotaPercent uint32 `json:"quotaPercent"`
}

func (policy CPUPolicy) Valid(vcpus uint) bool {
	if policy == (CPUPolicy{}) {
		return true
	}
	return policy.Weight > 0 && policy.Weight <= MaxCPUWeight && (uint64(policy.QuotaPercent)+99)/100 <= uint64(vcpus)
}

func CPUControllerAvailable() bool {
	controllers, err := os.ReadFile("/sys/fs/cgroup/cgroup.controllers")
	return err == nil && strings.Contains(" "+strings.TrimSpace(string(controllers))+" ", " cpu ")
}

func ApplyVMCPUPolicy(ctx context.Context, vm Definition) error {
	if err := checkHostAffinity(vm.ID); err != nil {
		return err
	}
	if err := applyReservation(ctx, vm); err != nil {
		return err
	}
	if vm.CPUPolicy == (CPUPolicy{}) {
		return nil
	}
	if !ValidID(vm.ID) || !vm.CPUPolicy.Valid(vm.VCPUs) || !CPUControllerAvailable() {
		return ErrVMCPUPolicyUnavailable
	}
	return applyCPUPolicy(ctx, "bbhyper-vm@"+vm.ID+".service", vm.CPUPolicy)
}

func applyCPUPolicy(ctx context.Context, unit string, policy CPUPolicy) error {
	quota := "CPUQuota="
	if policy.QuotaPercent != 0 {
		quota += strconv.FormatUint(uint64(policy.QuotaPercent), 10) + "%"
	}
	weight := "CPUWeight=" + strconv.FormatUint(uint64(policy.Weight), 10)
	if output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "set-property", "--runtime", unit, weight, quota).CombinedOutput(); err != nil {
		return fmt.Errorf("%w: systemd: %s: %v", ErrVMCPUPolicyUnavailable, strings.TrimSpace(string(output)), err)
	}
	group, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--property=ControlGroup", "--value", unit).Output()
	name := strings.TrimSpace(string(group))
	if err != nil || !strings.HasPrefix(name, "/") || filepath.Clean(name) != name || filepath.Base(name) != unit {
		return ErrVMCPUPolicyUnavailable
	}
	path := filepath.Join("/sys/fs/cgroup", strings.TrimPrefix(name, "/"))
	actualWeight, err := os.ReadFile(filepath.Join(path, "cpu.weight"))
	if err != nil || strings.TrimSpace(string(actualWeight)) != strconv.Itoa(int(policy.Weight)) {
		return ErrVMCPUPolicyUnavailable
	}
	actualQuota, err := os.ReadFile(filepath.Join(path, "cpu.max"))
	if err != nil || !cpuQuotaMatches(string(actualQuota), policy.QuotaPercent) {
		return ErrVMCPUPolicyUnavailable
	}
	return nil
}

func cpuQuotaMatches(value string, percent uint32) bool {
	fields := strings.Fields(value)
	if len(fields) != 2 {
		return false
	}
	if percent == 0 {
		return fields[0] == "max"
	}
	quota, quotaErr := strconv.ParseUint(fields[0], 10, 64)
	period, periodErr := strconv.ParseUint(fields[1], 10, 32)
	return quotaErr == nil && periodErr == nil && period > 0 && quota == period*uint64(percent)/100
}
