package update

import "testing"

func TestKernelDependencySelectsOneBootImage(t *testing.T) {
	const target = "6.12.118+deb13-amd64"
	got, err := kernelDependency("linux-base (>= 4.12), linux-image-" + target + " (= 6.12.118-1)")
	if err != nil || got != target {
		t.Fatalf("kernel target = %q, err = %v", got, err)
	}
	for _, invalid := range []string{
		"linux-image-amd64, linux-base",
		"linux-image-" + target + " | linux-image-6.12.119+deb13-amd64",
		"linux-image-../6.12-amd64",
	} {
		if got, err := kernelDependency(invalid); err == nil {
			t.Errorf("selected %q from %q", got, invalid)
		}
	}
}
