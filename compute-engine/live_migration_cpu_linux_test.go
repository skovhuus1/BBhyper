//go:build linux

package compute

import (
	"errors"
	"os"
	"slices"
	"testing"
)

func TestNativeLiveMigrationCPU(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_MIGRATION_CPU") != "1" {
		t.Skip("requires a disposable Linux host with QEMU and KVM")
	}
	d := Definition{VCPUs: 2, MemoryMiB: 64}
	source, err := probeLiveMigrationCPU(t.Context(), d, "q35", "kvm", kvmGuestCPUModel)
	if err != nil || !source.Valid() {
		t.Fatalf("could not measure the running QEMU CPU model: %+v, %v", source, err)
	}
	t.Logf("KVM exposed %s with TSC frequency %d Hz", source.Machine, source.TSCFrequency)
	if err := verifyLiveMigrationCPU(t.Context(), d, source); err != nil {
		t.Fatalf("receiver could not reproduce the source CPU: %v", err)
	}
	// SSSE3 is off by default in qemu64. Realize the same model with it
	// enabled and confirm the mismatch is detected from QEMU's features.
	changed, err := probeLiveMigrationCPU(t.Context(), d, source.Machine, "kvm", kvmGuestCPUModel+",ssse3=on")
	if err != nil {
		t.Fatalf("could not start the variant KVM CPU: %v", err)
	}
	if changed.Fingerprint == source.Fingerprint || !errors.Is(verifyLiveMigrationCPU(t.Context(), d, changed), ErrLiveMigrationCPUMismatch) {
		t.Fatal("the destination accepted an actual CPUID feature mismatch")
	}
	if _, err := probeLiveMigrationCPU(t.Context(), d, "q35", "tcg", kvmGuestCPUModel); !errors.Is(err, ErrLiveMigrationCPUUnsupported) {
		t.Fatalf("an emulated CPU was accepted for KVM migration: %v", err)
	}
	if _, err := probeLiveMigrationCPU(t.Context(), d, "q35", "kvm", "host"); !errors.Is(err, ErrLiveMigrationCPUUnsupported) {
		t.Fatalf("host passthrough was accepted for cross-host migration: %v", err)
	}
	wrongMachine := source
	wrongMachine.Machine = "pc-q35-999.0"
	if err := verifyLiveMigrationCPU(t.Context(), d, wrongMachine); !errors.Is(err, ErrLiveMigrationCPUMismatch) {
		t.Fatalf("an unavailable machine type was accepted: %v", err)
	}
	d.ID = NewID()
	args, err := qemuArgumentsForCPU(d, "/tmp/bbh-cpu-test.qcow2", "/run/bbh-cpu-test.sock", "", "kvm", source)
	if err != nil || !slices.Contains(args, source.Machine) || !slices.Contains(args, source.qemuOptions()) {
		t.Fatalf("incoming launcher dropped the verified CPU settings: %v", err)
	}
}
