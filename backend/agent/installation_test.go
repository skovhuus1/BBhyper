package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

func TestFinishInstallationPersistsOnlyAfterEjectAndCanReplay(t *testing.T) {
	dir := t.TempDir()
	machine := compute.Definition{Version: compute.Version, ID: compute.NewID(), Name: "Install test", VCPUs: 1,
		MemoryMiB: 512, DiskGiB: 8, ISO: "ubuntu.iso", ISOSHA256: strings.Repeat("a", 64), ISOTemporary: true,
		ISOCacheID: compute.NewID()}
	if err := compute.Save(dir, machine); err != nil {
		t.Fatal(err)
	}
	attachment := machine.AttachedISO()
	calls := 0
	eject := func(_ context.Context, definition compute.Definition) (compute.Status, error) {
		calls++
		if definition != machine {
			t.Fatalf("unexpected VM definition %v", definition)
		}
		if calls == 1 {
			return compute.Status{}, compute.ErrMediaLocked
		}
		return compute.Status{State: "running", Running: true}, nil
	}
	state := func(_ context.Context, id string) (compute.Status, error) {
		if id != machine.ID {
			t.Fatalf("unexpected VM ID %s", id)
		}
		return compute.Status{State: "running", Running: true}, nil
	}
	wrongMedia := attachment
	wrongMedia.SHA256 = strings.Repeat("b", 64)
	var failure VMError
	if _, err := finishInstallation(t.Context(), machine.ID, FinishInstallationInput{ISOAttachment: wrongMedia}, dir, nil, eject, state); !errors.As(err, &failure) || failure.Code != "vm_iso_changed" || calls != 0 {
		t.Fatalf("expected mismatch with no eject, got %v", err)
	}
	if _, err := finishInstallation(t.Context(), machine.ID, FinishInstallationInput{ISOAttachment: attachment}, dir, nil, eject, state); !errors.As(err, &failure) || failure.Code != "vm_iso_locked" {
		t.Fatalf("expected a locked ISO, got %v", err)
	}
	if actual, err := compute.Load(dir, machine.ID); err != nil || actual != machine {
		t.Fatalf("failed eject changed the VM: %v, %v", actual, err)
	}
	keep := FinishInstallationInput{ISOAttachment: attachment, KeepISO: true}
	failPin := func(media.CacheReference) error { return errors.New("unable to record pin") }
	if _, err := finishInstallation(t.Context(), machine.ID, keep, dir, failPin, eject, state); !errors.As(err, &failure) || failure.Code != "vm_iso_pin_unavailable" || calls != 1 {
		t.Fatalf("failed pin still ejected the ISO: %v", err)
	}
	pinned := 0
	pin := func(ref media.CacheReference) error {
		if !ref.Valid() || ref.ID != machine.ISOCacheID || ref.SHA256 != machine.ISOSHA256 {
			t.Fatalf("wrong ISO generation was pinned: %v", ref)
		}
		pinned++
		return nil
	}
	for range 2 {
		got, err := finishInstallation(t.Context(), machine.ID, keep, dir, pin, eject, state)
		if err != nil || got != (VMResult{ID: machine.ID, State: "running"}) {
			t.Fatalf("eject or replay failed: %v, %v", got, err)
		}
	}
	actual, err := compute.Load(dir, machine.ID)
	if err != nil || actual.AttachedISO() != (compute.ISOAttachment{}) || actual.FinishedInstallation != attachment ||
		actual.ISOCacheID != "" || actual.FinishedCacheID != machine.ISOCacheID || calls != 2 || pinned != 2 {
		t.Fatalf("unexpected persisted definition or extra eject: %v, %v, calls=%d", actual, err, calls)
	}
	if iso, err := actual.ISOFile(t.TempDir()); err != nil || iso != "" {
		t.Fatalf("the next boot would attach an ISO: %q, %v", iso, err)
	}
}
