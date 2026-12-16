package compute

import "testing"

func TestMigrationCPUProfile(t *testing.T) {
	base := "flags : lm sse2 cx8 cmov fxsr sse4_2"
	if err := checkCPUFeatures(base+" popcnt\n"+base, true); err == nil || err.Error() != "CPU 1 missing popcnt" {
		t.Fatal(err)
	}
	if err := checkCPUFeatures(base, false); err != nil {
		t.Fatal(err)
	}
}
