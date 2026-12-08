package storage

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func testNativeVMVolumeReplacement(t *testing.T, run func(string, ...string) string, name, poolGUID string) {
	const size = 16 << 20
	identity := strings.Repeat("4", 64)
	originalData := []byte("unchanged original disk")
	restoredData := []byte("verified replacement disk")
	for step, phase := range []string{"before cutover", "after retiring", "after publication"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			id := fmt.Sprintf("ce9d21ec-2263-4f5c-bc35-4de6a750e05%d", step)
			before, err := CreateVMVolume(ctx, id, poolGUID, size)
			if err != nil {
				t.Fatal(err)
			}
			old, err := OpenVMVolumeDevice(ctx, id, before.Ref, size)
			if err != nil {
				t.Fatal(err)
			}
			_, err = old.WriteAt(originalData, 4096)
			closeErr := old.Close()
			if err != nil || closeErr != nil {
				t.Fatalf("seed old volume: %v / %v", err, closeErr)
			}
			after, err := PrepareVMReplacementVolume(ctx, id, before.Ref, size, identity, nil)
			if err != nil {
				t.Fatal(err)
			}
			if repeat, err := PrepareVMReplacementVolume(ctx, id, before.Ref, size, identity, nil); err != nil || repeat.Ref != after.Ref {
				t.Fatalf("staging replay changed the replacement identity: %+v / %v", repeat.Ref, err)
			}
			staged, err := OpenVMReplacementVolume(ctx, id, after.Ref, size, identity)
			if err != nil {
				t.Fatal(err)
			}
			_, err = staged.WriteAt(restoredData, 4096)
			closeErr = staged.Close()
			if err != nil || closeErr != nil {
				t.Fatalf("seed replacement volume: %v / %v", err, closeErr)
			}
			if err := PublishVMReplacementVolume(ctx, id, before.Ref, after.Ref, strings.Repeat("9", 64), false); !errors.Is(err, ErrVMVolumeChanged) {
				t.Fatalf("wrong approval was accepted: %v", err)
			}
			active := name + "/bbhyper-vm-" + id
			retired := name + "/bbhyper-restore-retired-" + id
			staging := name + "/bbhyper-restore-stage-" + id
			run("zfs", "snapshot", active+"@keep")
			if err := PublishVMReplacementVolume(ctx, id, before.Ref, after.Ref, identity, false); !errors.Is(err, ErrVMVolumeDependents) {
				t.Fatalf("the active snapshot did not block replacement: %v", err)
			}
			run("zfs", "destroy", active+"@keep")
			if step > 0 {
				run("zfs", "rename", active, retired)
			}
			if step > 1 {
				run("zfs", "rename", staging, active)
			}
			if err := PublishVMReplacementVolume(ctx, id, before.Ref, after.Ref, identity, false); err != nil {
				t.Fatal(err)
			}
			_, _, oldTarget, err := vmReplacementTargets(ctx, id, poolGUID)
			if err != nil {
				t.Fatal(err)
			}
			prior, err := oldTarget.read(ctx, before.Ref.VolumeGUID)
			if err != nil || prior.Ref != before.Ref {
				t.Fatalf("old volume was released before the definition commit: %+v, %v", prior.Ref, err)
			}
			current, err := OpenVMVolumeForRead(ctx, id, after.Ref, size)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]byte, len(restoredData))
			_, err = current.ReadAt(got, 4096)
			closeErr = current.Close()
			if err != nil || closeErr != nil || !bytes.Equal(got, restoredData) {
				t.Fatalf("restored disk: %q, %v / %v", got, err, closeErr)
			}
			for range 2 {
				if err := PublishVMReplacementVolume(ctx, id, before.Ref, after.Ref, identity, true); err != nil {
					t.Fatal(err)
				}
				if err := ReleaseReplacedVMVolume(ctx, id, before.Ref, after.Ref, identity); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := oldTarget.read(ctx, before.Ref.VolumeGUID); !errors.Is(err, ErrVMVolumeNotFound) {
				t.Fatalf("retired volume still present: %v", err)
			}
			if err := DestroyVMVolume(ctx, id, after.Ref); err != nil {
				t.Fatal(err)
			}
		})
	}
}
