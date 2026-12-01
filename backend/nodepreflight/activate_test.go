package nodepreflight

import "testing"

func TestActivationRetryPreservesInventoryApproval(t *testing.T) {
	approved := Report{
		Hostname: "compute-01",
		OS:       OS{ID: "debian", Version: "13", Kernel: "6.12.1"},
		Status:   "compatible",
		Services: []string{"ssh.service"},
		Findings: []string{},
	}
	retry := approved
	retry.OS.Kernel = "6.12.2"
	retry.Status = "review_required"
	retry.Services = []string{"bbh-remote-agent.service", "ssh.service"}
	retry.Findings = []string{"existing_bbhyper"}
	if !sameActivationInventory(approved, retry) {
		t.Fatal("a completed agent activation and kernel change prevented retry")
	}
	t.Run("additional workload", func(t *testing.T) {
		changed := retry
		changed.Services = append(changed.Services, "postgresql.service")
		changed.Findings = append(changed.Findings, "active_workloads")
		if sameActivationInventory(approved, changed) {
			t.Fatal("a new workload bypassed the approved inventory")
		}
	})
	t.Run("unsupported system", func(t *testing.T) {
		changed := retry
		changed.Status = "unsupported"
		if sameActivationInventory(approved, changed) {
			t.Fatal("an unsupported system bypassed the approved inventory")
		}
	})
	t.Run("additional guest", func(t *testing.T) {
		changed := retry
		changed.VMs = 1
		if sameActivationInventory(approved, changed) {
			t.Fatal("a new guest bypassed the approved inventory")
		}
	})
}
