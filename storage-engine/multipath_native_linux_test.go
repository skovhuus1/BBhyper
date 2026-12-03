//go:build linux

package storage

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeMultipathContinuesIOAfterPathLoss(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_MULTIPATH") != "1" || os.Geteuid() != 0 {
		t.Skip("requires a disposable scsi_debug and multipathd fixture")
	}
	await := func(match func(MultipathInventory) bool) MultipathInventory {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		var current MultipathInventory
		for time.Now().Before(deadline) {
			current = ObserveMultipath(t.Context())
			if match(current) {
				return current
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatalf("multipath inventory did not converge: %+v", current)
		return MultipathInventory{}
	}
	initial := await(func(current MultipathInventory) bool {
		if !current.Valid() || current.State != "available" || len(current.Maps) != 1 {
			return false
		}
		lun := current.Maps[0]
		return lun.Managed && !lun.Suspended && len(lun.Paths) == 2 &&
			lun.Paths[0].Usable() && lun.Paths[1].Usable() && lun.Paths[0].Revision != "" && lun.Paths[1].Revision != ""
	})
	lun := initial.Maps[0]
	for _, path := range lun.Paths {
		base := filepath.Join(multipathSysBlock, path.Name)
		if model := readBlockValue(filepath.Join(base, "device", "model")); !strings.HasPrefix(model, "scsi_debug") || !IsMultipathMember(path.Name) {
			t.Fatalf("fixture denied an unexpected device %s (%s)", path.Name, model)
		}
	}
	file, err := os.OpenFile(filepath.Join("/dev", lun.Device), os.O_RDWR|os.O_SYNC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	const offset = 1 << 20
	marker := bytes.Repeat([]byte{0x36, 0x7d, 0xa2, 0xb9}, 1024)
	progress := make(chan struct{})
	stop := make(chan struct{})
	done := make(chan error, 1)
	defer close(stop)
	go func() {
		read := make([]byte, len(marker))
		for {
			if _, err := file.WriteAt(marker, offset); err != nil {
				done <- fmt.Errorf("write through LUN: %w", err)
				return
			}
			if _, err := file.ReadAt(read, offset); err != nil || !bytes.Equal(marker, read) {
				done <- fmt.Errorf("verify data through LUN: %v", err)
				return
			}
			select {
			case <-stop:
				done <- nil
				return
			case progress <- struct{}{}:
			default:
			}
		}
	}()
	awaitIO := func() {
		t.Helper()
		select {
		case <-progress:
		case err := <-done:
			t.Fatalf("I/O stopped during path change: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("no I/O progress on the surviving path")
		}
	}
	awaitIO()

	first, second := lun.Paths[0], lun.Paths[1]
	change := MultipathPathChange{WWID: lun.WWID, Path: first.Name, Revision: first.Revision, Action: "fail"}
	if result, err := ChangeMultipathPath(t.Context(), change); err != nil || !result.Matches(change) {
		t.Fatalf("take one path out of service: %+v, %v", result, err)
	}
	awaitIO()
	last := MultipathPathChange{WWID: lun.WWID, Path: second.Name, Revision: second.Revision, Action: "fail"}
	if _, err := ChangeMultipathPath(t.Context(), last); !errors.Is(err, ErrMultipathLastPath) {
		t.Fatalf("the agent allowed the last usable path to fail: %v", err)
	}
	change.Action = "reinstate"
	if result, err := ChangeMultipathPath(t.Context(), change); err != nil || !result.Matches(change) {
		t.Fatalf("reinstate path: %+v, %v", result, err)
	}
	await(func(current MultipathInventory) bool {
		return len(current.Maps) == 1 && len(current.Maps[0].Paths) == 2 && current.Maps[0].Paths[0].Usable()
	})
	awaitIO()
	if err := os.WriteFile(filepath.Join(multipathSysBlock, first.Name, "device", "delete"), []byte("1\n"), 0200); err != nil {
		t.Fatal(err)
	}
	survived := await(func(current MultipathInventory) bool {
		return len(current.Maps) == 1 && current.Maps[0].WWID == lun.WWID &&
			current.Maps[0].Device == lun.Device && len(current.Maps[0].Paths) == 1 &&
			current.Maps[0].Paths[0].Name == second.Name && current.Maps[0].Paths[0].Usable()
	})
	awaitIO()
	t.Logf("verified continued I/O on one LUN %s after path loss, remaining device %s", lun.WWID, survived.Maps[0].Paths[0].Name)
}
