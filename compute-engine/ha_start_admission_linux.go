//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/host-os"
)

const vmAdmissionDirectory = "/run/bbhyper-vm-admission"

type vmStartupUnit struct {
	id         string
	state      string
	invocation string
	pid        uint64
}

func authorizeVMStartupCapacity(ctx context.Context, d Definition, directory string) error {
	if _, err := os.Lstat(ownershipDirectory); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("%w: %w", ErrVMHAAdmissionUnavailable, err)
	}
	invocation := os.Getenv("INVOCATION_ID")
	if directory != "/run/bbhyper-guest-"+d.ID || !systemdInvocationID.MatchString(invocation) {
		return ErrVMHAAdmissionUnavailable
	}
	probe, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	return withVMAdmissionLock(probe, func() error {
		policy, units, err := readVMAdmissionPolicy(probe)
		if err != nil {
			return err
		}
		if policy.Budget.GuestLimit != (cluster.HAResources{}) {
			if !slices.ContainsFunc(units, func(unit vmStartupUnit) bool {
				return unit.id == d.ID && unit.state == "activating" && unit.invocation == invocation
			}) {
				return ErrVMHAAdmissionUnavailable
			}
			if err := checkVMLaunchBudget(d, policy, units, vmAdmissionDirectory, DefinitionsDir); err != nil {
				return err
			}
		}
		return recordVMStartupClaim(vmAdmissionDirectory, d.ID, invocation)
	})
}

// CommitLiveMemoryEdit checks the enlarged VM against the same budget as a
// concurrent start, and makes the saved allocation visible before releasing it.
// The caller holds the lock on the VM definitions.
func CommitLiveMemoryEdit(ctx context.Context, definitions string, d Definition) error {
	if _, err := os.Lstat(ownershipDirectory); os.IsNotExist(err) {
		return CommitEdit(definitions, d)
	} else if err != nil {
		return fmt.Errorf("%w: %w", ErrVMHAAdmissionUnavailable, err)
	}
	probe, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	return withVMAdmissionLock(probe, func() error {
		policy, units, err := readVMAdmissionPolicy(probe)
		if err != nil {
			return err
		}
		if policy.Budget.GuestLimit != (cluster.HAResources{}) {
			if !slices.ContainsFunc(units, func(unit vmStartupUnit) bool {
				return unit.id == d.ID && unit.state == "active" && unit.pid != 0
			}) {
				return ErrVMHAAdmissionUnavailable
			}
			if err := checkVMLaunchBudget(d, policy, units, vmAdmissionDirectory, definitions); err != nil {
				return err
			}
		}
		return CommitEdit(definitions, d)
	})
}

func withVMAdmissionLock(ctx context.Context, work func() error) error {
	if err := os.Mkdir(vmAdmissionDirectory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%w: %w", ErrVMHAAdmissionUnavailable, err)
	}
	info, err := os.Lstat(vmAdmissionDirectory)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrVMHAAdmissionUnavailable, err)
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != 0 {
		return ErrVMHAAdmissionUnavailable
	}
	err = WithDefinitionLock(ctx, vmAdmissionDirectory, true, work)
	if err == nil || errors.Is(err, ErrVMHAReserve) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrVMHAAdmissionUnavailable, err)
}

func readVMAdmissionPolicy(ctx context.Context) (cluster.HAStartupPolicy, []vmStartupUnit, error) {
	node, err := localOwnershipNode()
	if err != nil {
		return cluster.HAStartupPolicy{}, nil, err
	}
	policy, err := cluster.ReadHostHAStartupPolicy(ctx, node)
	if err != nil || policy.Budget.GuestLimit == (cluster.HAResources{}) {
		return policy, nil, err
	}
	_, total := hostos.ReadMemory()
	if total == nil || *total <= 0 || uint64(*total)>>20 < policy.Budget.GuestLimit.MemoryMiB {
		return cluster.HAStartupPolicy{}, nil, ErrVMHAAdmissionUnavailable
	}
	units, err := readVMStartupUnits(ctx)
	return policy, units, err
}

func readVMStartupUnits(ctx context.Context) ([]vmStartupUnit, error) {
	output, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--all",
		"--property=Id,ActiveState,InvocationID,MainPID", "bbhyper-vm@*.service").Output()
	if err != nil {
		return nil, err
	}
	return parseVMStartupUnits(string(output))
}

func parseVMStartupUnits(output string) ([]vmStartupUnit, error) {
	var units []vmStartupUnit
	for _, block := range strings.Split(strings.TrimSpace(output), "\n\n") {
		if block == "" {
			continue
		}
		var unit vmStartupUnit
		for _, field := range strings.Split(block, "\n") {
			key, value, _ := strings.Cut(field, "=")
			switch key {
			case "Id":
				unit.id = strings.TrimSuffix(strings.TrimPrefix(value, "bbhyper-vm@"), ".service")
				if value != "bbhyper-vm@"+unit.id+".service" || !ValidID(unit.id) {
					return nil, ErrVMHAAdmissionUnavailable
				}
			case "ActiveState":
				unit.state = value
			case "InvocationID":
				unit.invocation = value
			case "MainPID":
				pid, err := strconv.ParseUint(value, 10, 64)
				if err != nil {
					return nil, err
				}
				unit.pid = pid
			}
		}
		if unit.id == "" || unit.state == "" {
			return nil, ErrVMHAAdmissionUnavailable
		}
		units = append(units, unit)
	}
	return units, nil
}

func checkVMLaunchBudget(d Definition, policy cluster.HAStartupPolicy, units []vmStartupUnit, claims, definitions string) error {
	ordinary := cluster.HAResources{
		VCPUs:     policy.Budget.GuestLimit.VCPUs - policy.Budget.Available.VCPUs,
		MemoryMiB: policy.Budget.GuestLimit.MemoryMiB - policy.Budget.Available.MemoryMiB,
	}
	protected := policy.Budget.Available
	total := policy.Budget.GuestLimit
	charge := func(vm Definition, requested bool) bool {
		use := cluster.HAResources{VCPUs: uint64(vm.VCPUs), MemoryMiB: vm.MemoryMiB}
		if !deductVMStartupResources(&total, use) {
			return false
		}
		budget := &ordinary
		if reserved, ok := policy.Protected[vm.Ownership]; ok {
			if reserved != use {
				return false
			}
			budget = &protected
		}
		if deductVMStartupResources(budget, use) {
			return true
		}
		// Existing workloads keep running after an administrator lowers their
		// sub-budget. Count them against the total and close that sub-budget.
		*budget = cluster.HAResources{}
		return !requested
	}
	for _, unit := range units {
		if unit.id == d.ID {
			continue
		}
		live, err := unit.holdsCapacity(claims)
		if err != nil {
			return err
		}
		if live {
			vm, err := Load(definitions, unit.id)
			if err != nil {
				return err
			}
			if !charge(vm, false) {
				return ErrVMHAReserve
			}
		}
	}
	if !charge(d, true) {
		return ErrVMHAReserve
	}
	return nil
}

func (unit vmStartupUnit) holdsCapacity(claims string) (bool, error) {
	switch unit.state {
	case "active", "deactivating", "reloading", "refreshing":
		return true, nil
	case "activating":
		if unit.pid != 0 {
			return true, nil
		}
		if !systemdInvocationID.MatchString(unit.invocation) {
			return false, ErrVMHAAdmissionUnavailable
		}
		claim, err := os.ReadFile(filepath.Join(claims, unit.id))
		if os.IsNotExist(err) {
			return false, nil
		}
		return string(claim) == unit.invocation, err
	case "inactive", "failed", "maintenance":
		return false, nil
	default:
		return false, ErrVMHAAdmissionUnavailable
	}
}

func deductVMStartupResources(budget *cluster.HAResources, use cluster.HAResources) bool {
	if budget.VCPUs < use.VCPUs || budget.MemoryMiB < use.MemoryMiB {
		return false
	}
	budget.VCPUs -= use.VCPUs
	budget.MemoryMiB -= use.MemoryMiB
	return true
}

func recordVMStartupClaim(dir, id, invocation string) error {
	file, err := os.CreateTemp(dir, ".startup-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(invocation)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(dir, id))
}
