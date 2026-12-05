package compute

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"time"
)

const MaxVMStartDelaySeconds = 3600

type VMStartPolicy struct {
	Autostart    bool                `json:"autostart"`
	DelaySeconds uint16              `json:"delaySeconds"`
	Dependencies VMStartDependencies `json:"dependencies,omitempty"`
}

func (policy VMStartPolicy) Valid() bool {
	return policy.DelaySeconds <= MaxVMStartDelaySeconds && policy.Dependencies.valid()
}

var ErrVMDependencyCycle = errors.New("VM startup dependencies contain a cycle")

// VMDependencyOrder visits each dependency before any VM that needs it.
func VMDependencyOrder(ids []string, policyFor func(string) (VMStartPolicy, error)) ([]string, error) {
	visited := make(map[string]bool)
	var order []string
	var visit func(string) error
	visit = func(id string) error {
		if finished, seen := visited[id]; seen {
			if !finished {
				return fmt.Errorf("%w at %s", ErrVMDependencyCycle, id)
			}
			return nil
		}
		visited[id] = false
		policy, err := policyFor(id)
		if err != nil {
			return fmt.Errorf("load startup policy for VM %s: %w", id, err)
		}
		for _, dependency := range policy.Dependencies.IDs() {
			if err := visit(dependency); err != nil {
				return err
			}
		}
		visited[id] = true
		order = append(order, id)
		return nil
	}
	for _, id := range ids {
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func VMAutostartEnabled(ctx context.Context) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	output, err := exec.CommandContext(probe, "/usr/bin/systemctl", "show", "--property=ExecStartPost", "--value", "bbh-agent.service").Output()
	return err == nil && bytes.Contains(output, []byte("/usr/lib/bbhyper/bbhyper-compute vm-autostart "))
}
