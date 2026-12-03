//go:build linux

package agent

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

func TestNativeMultipathContinuesIOAfterPathLoss(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_MULTIPATH") != "1" || os.Geteuid() != 0 {
		t.Skip("requires a disposable scsi_debug and multipathd fixture")
	}
	const sysBlock = "/sys/class/block"
	provider := Linux{AgentID: compute.NewID(), Version: "0.1.0"}
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{25}, 32))
	handler, err := Handler(token, provider.AgentID, provider.Inventory, nil, nil, nil, nil, nil, nil, nil, NativeOperations{
		ChangeMultipathPath: provider.ChangeMultipathPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	server, trust, identity := startTestAgentTLS(t, handler, true)
	client, err := NewClient(server.URL, token, trust, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	await := func(match func(storage.MultipathInventory) bool) storage.MultipathInventory {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		var current storage.MultipathInventory
		for time.Now().Before(deadline) {
			snapshot, err := client.Inventory(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.Capabilities.Multipath != nil {
				current = *snapshot.Capabilities.Multipath
				if match(current) {
					return current
				}
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatalf("multipath inventory did not converge: %+v", current)
		return storage.MultipathInventory{}
	}
	bothPathsReady := func(current storage.MultipathInventory) bool {
		if !current.Valid() || current.State != "available" || len(current.Maps) != 1 {
			return false
		}
		lun := current.Maps[0]
		return lun.Managed && !lun.Suspended && len(lun.Paths) == 2 &&
			lun.Paths[0].Usable() && lun.Paths[1].Usable() && lun.Paths[0].Revision != "" && lun.Paths[1].Revision != ""
	}
	initial := await(bothPathsReady)
	lun := initial.Maps[0]
	for _, path := range lun.Paths {
		base := filepath.Join(sysBlock, path.Name)
		model, err := os.ReadFile(filepath.Join(base, "device", "model"))
		if err != nil || !strings.HasPrefix(string(model), "scsi_debug") || !storage.IsMultipathMember(path.Name) {
			t.Fatalf("fixture denied an unexpected device %s (%s)", path.Name, model)
		}
	}
	disks, err := readDisks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, disk := range disks {
		for _, path := range lun.Paths {
			if disk.Device == "/dev/"+path.Name {
				t.Fatalf("the physical disk inventory exposed path %s as a separate drive", disk.Device)
			}
		}
	}
	ready := await(bothPathsReady)
	first, second := ready.Maps[0].Paths[0], ready.Maps[0].Paths[1]
	change := storage.MultipathPathChange{WWID: lun.WWID, Path: first.Name, Revision: first.Revision, Action: "fail"}
	if result, err := client.ChangeMultipathPath(t.Context(), provider.AgentID, compute.NewID(), change); err != nil || !result.Matches(change) {
		t.Fatalf("take one path out of service: %+v, %v", result, err)
	}
	last := storage.MultipathPathChange{WWID: lun.WWID, Path: second.Name, Revision: second.Revision, Action: "fail"}
	var failure VMError
	if _, err := client.ChangeMultipathPath(t.Context(), provider.AgentID, compute.NewID(), last); !errors.As(err, &failure) || failure.Code != "multipath_last_path" {
		t.Fatalf("the agent allowed the last usable path to fail: %v", err)
	}
	change.Action = "reinstate"
	if result, err := client.ChangeMultipathPath(t.Context(), provider.AgentID, compute.NewID(), change); err != nil || !result.Matches(change) {
		t.Fatalf("reinstate path: %+v, %v", result, err)
	}
	await(bothPathsReady)
	t.Logf("verified administrative fail and reinstate for %s through the agent", first.Name)

	file, err := os.OpenFile(filepath.Join("/dev", lun.Device), os.O_RDWR|unix.O_DIRECT|os.O_SYNC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	const offset, blockSize = 1 << 20, 4096
	buffer, err := unix.Mmap(-1, 0, 2*blockSize, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE|unix.MAP_ANON)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Munmap(buffer)
	marker, read := buffer[:blockSize], buffer[blockSize:]
	copy(marker, bytes.Repeat([]byte{0x36, 0x7d, 0xa2, 0xb9}, blockSize/4))
	progress := make(chan struct{})
	stop := make(chan struct{})
	stopped := make(chan struct{})
	failures := make(chan error, 1)
	defer func() {
		close(stop)
		<-stopped
	}()
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
			marker[0]++
			if _, err := file.WriteAt(marker, offset); err != nil {
				failures <- fmt.Errorf("write through LUN: %w", err)
				return
			}
			if _, err := file.ReadAt(read, offset); err != nil || !bytes.Equal(marker, read) {
				failures <- fmt.Errorf("verify data through LUN: %v", err)
				return
			}
			select {
			case progress <- struct{}{}:
			default:
			}
		}
	}()
	awaitIO := func() {
		t.Helper()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-progress:
		case err := <-failures:
			t.Fatalf("I/O stopped during path change: %v", err)
		case <-timer.C:
			t.Fatal("no I/O progress on the surviving path")
		}
	}
	awaitIO()
	if err := os.WriteFile(filepath.Join(sysBlock, first.Name, "device", "delete"), []byte("1\n"), 0200); err != nil {
		t.Fatal(err)
	}
	survived := await(func(current storage.MultipathInventory) bool {
		return len(current.Maps) == 1 && current.Maps[0].WWID == lun.WWID &&
			current.Maps[0].Device == lun.Device && len(current.Maps[0].Paths) == 1 &&
			current.Maps[0].Paths[0].Name == second.Name && current.Maps[0].Paths[0].Usable()
	})
	awaitIO()
	awaitIO()
	t.Logf("verified continued I/O on one LUN %s after path loss, remaining device %s", lun.WWID, survived.Maps[0].Paths[0].Name)
}
