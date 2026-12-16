package compute

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

type HostAffinity struct {
	VM      string   `json:"vm"`
	Require []string `json:"require"`
	Exclude []string `json:"exclude"`
}

func allowedOnHost(data []byte, vm, node string) error {
	var policies []HostAffinity
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&policies); err != nil {
		return err
	}
	if policies == nil || dec.Decode(new(any)) != io.EOF || !ValidID(node) {
		return fmt.Errorf("invalid affinity policy or host identity")
	}
	for _, p := range policies {
		if !ValidID(p.VM) || len(p.Require)+len(p.Exclude) == 0 {
			return fmt.Errorf("invalid affinity rule for %s", p.VM)
		}
		for _, id := range append(slices.Clone(p.Require), p.Exclude...) {
			if !ValidID(id) {
				return fmt.Errorf("invalid affinity node %s", id)
			}
		}
		if p.VM != vm {
			continue
		}
		if slices.Contains(p.Exclude, node) {
			return fmt.Errorf("anti-affinity excludes host %s for VM %s", node, vm)
		}
		if len(p.Require) > 0 && !slices.Contains(p.Require, node) {
			return fmt.Errorf("VM %s requires a host in %v, got %s", vm, p.Require, node)
		}
	}
	return nil
}

func checkHostAffinity(vm string) error {
	data, err := os.ReadFile("/etc/bbhyper/affinity.json")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	node, err := os.ReadFile("/etc/bbhyper-agent/agent-id")
	if err != nil {
		return err
	}
	return allowedOnHost(data, vm, strings.TrimSpace(string(node)))
}
