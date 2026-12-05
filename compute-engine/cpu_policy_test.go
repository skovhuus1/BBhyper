package compute

import (
	"fmt"
	"testing"
)

func TestVMCPUPolicyBoundsAndPreflight(t *testing.T) {
	for _, tc := range []struct {
		policy CPUPolicy
		valid  bool
	}{
		{CPUPolicy{}, true},
		{CPUPolicy{Weight: 100, QuotaPercent: 0}, true},
		{CPUPolicy{Weight: MaxCPUWeight, QuotaPercent: 200}, true},
		{CPUPolicy{Weight: 1, QuotaPercent: 201}, false},
		{CPUPolicy{Weight: MaxCPUWeight + 1}, false},
		{CPUPolicy{QuotaPercent: 100}, false},
	} {
		if got := tc.policy.Valid(2); got != tc.valid {
			t.Errorf("policy %+v valid = %t, want %t", tc.policy, got, tc.valid)
		}
	}
	for value, pct := range map[string]uint32{"max 100000": 0, "75000 100000": 75, "400000 100000": 400} {
		if !cpuQuotaMatches(value, pct) || cpuQuotaMatches(value, pct+1) {
			t.Errorf("policy verification compared %q incorrectly at %d%%", value, pct)
		}
	}
	line := fmt.Sprintf("ExecStartPre={ path=/usr/lib/bbhyper/bbhyper-compute ; argv[]=/usr/lib/bbhyper/bbhyper-compute network-up %s ; ignore_errors=no ; start_time=[x] ; stop_time=[x] ; pid=1 ; code=exited ; status=%d }", NewID(), CPUPolicyExitCode)
	if err := parseVMPreflightError(line); err != ErrVMCPUPolicyUnavailable {
		t.Fatalf("preflight failure was not classified as a CPU policy error: %v", err)
	}
}
