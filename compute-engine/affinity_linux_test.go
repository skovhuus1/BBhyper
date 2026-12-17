package compute

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"virtualization-platform/cluster-engine"
)

func TestNativeAffinity(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_AFFINITY") != "1" {
		t.Skip("requires disposable /etc")
	}
	node, other, vm := NewID(), NewID(), NewID()
	if err := os.WriteFile("/etc/bbhyper-agent/agent-id", []byte(node), 0600); err != nil {
		t.Fatal(err)
	}
	d := Definition{ID: vm, Version: Version, Name: "affinity", VCPUs: 1, MemoryMiB: 512, DiskGiB: 1}
	policy := cluster.HAProtection{VM: cluster.VM{ID: vm, ClusterID: NewID()}}
	move := RolloutMove{VM: policy.VM, Phase: "prepare"}
	for _, rule := range []HostAffinity{{VM: vm, Require: []string{other}}, {VM: vm, Exclude: []string{node}}, {VM: vm, Require: []string{node}}} {
		data, _ := json.Marshal([]HostAffinity{rule})
		if err := os.WriteFile("/etc/bbhyper/affinity.json", data, 0600); err != nil {
			t.Fatal(err)
		}
		if len(rule.Require) > 0 && rule.Require[0] == node {
			if err := Save(DefinitionsDir, d); err != nil {
				t.Fatal(err)
			}
			continue
		}
		_, haErr := checkHAStaging(t.Context(), policy, cluster.Handoff{})
		for _, err := range []error{Save(DefinitionsDir, d), ApplyVMCPUPolicy(t.Context(), d), move.execute(t.Context(), cluster.NodeBoot{}, false, false, ""), haErr} {
			if err == nil || !strings.Contains(err.Error(), vm) {
				t.Fatal("missing placement explanation", err)
			}
		}
	}
}
