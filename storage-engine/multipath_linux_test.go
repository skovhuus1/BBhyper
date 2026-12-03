//go:build linux

package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMultipathCorrelatesKernelMapAndDaemonPaths(t *testing.T) {
	dir := t.TempDir()
	put := func(name, value string) {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("dm-0/dm/uuid", "LVM-unrelated")
	put("dm-2/dm/uuid", "mpath-36005076303ffc56200000000000010aa")
	put("dm-2/dm/name", "shared-lun")
	put("dm-2/dm/suspended", "0")
	put("dm-2/diskseq", "21")
	put("dm-2/size", "32768")
	put("sda/dev", "8:0")
	put("sda/diskseq", "1")
	put("sda/device/state", "running")
	put("sdb/dev", "8:16")
	put("sdb/diskseq", "2")
	put("sdb/device/state", "transport-offline")
	slaves := filepath.Join(dir, "dm-2", "slaves")
	if err := os.Mkdir(slaves, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sda", "sdb"} {
		if err := os.Symlink(filepath.Join(dir, name), filepath.Join(slaves, name)); err != nil {
			t.Fatal(err)
		}
	}
	const boot = "82711d74-4117-4e31-90b0-ab86facb6865"
	const daemon = `{
		"major_version":0,"minor_version":1,
		"maps":[
			{"uuid":"36005076303ffc56200000000000010aa","sysfs":"dm-2","dm_st":"active","path_groups":[
				{"group":1,"paths":[{"dev":"sda","dev_t":"8:0","dev_st":"running","dm_st":"active","chk_st":"ready"}]},
				{"group":2,"paths":[{"dev":"sdb","dev_t":"8:16","dev_st":"running","dm_st":"failed","chk_st":"faulty"},
					{"dev":"sdc","dev_t":"8:32","dev_st":"running","dm_st":"active","chk_st":"ready"}]}
			]},
			{"uuid":"external-namespace","sysfs":"nvme0n1","dm_st":"active"}
		]}`
	read := func() MultipathInventory {
		t.Helper()
		inventory, err := scanMultipath(dir)
		if err != nil || len(inventory.Maps) != 1 || inventory.State != "kernel_only" {
			t.Fatalf("kernel did not report one LUN: %+v, %v", inventory, err)
		}
		if err := mergeMultipath(&inventory, dir, boot, []byte(daemon)); err != nil {
			t.Fatal(err)
		}
		inventory.State = "available"
		if !inventory.Valid() {
			t.Fatalf("merged inventory is invalid: %+v", inventory)
		}
		return inventory
	}
	inventory := read()
	lun := inventory.Maps[0]
	if lun.SizeBytes != 16<<20 || !lun.Managed || len(lun.Paths) != 2 || !lun.Paths[0].Usable() ||
		lun.Paths[1].DeviceState != "offline" || lun.Paths[1].Usable() || lun.Paths[0].Revision == "" {
		t.Fatalf("kernel and daemon did not agree on the real paths: %+v", lun)
	}
	changed := MultipathPathChange{WWID: lun.WWID, Path: "sda", Revision: lun.Paths[0].Revision, Action: "fail"}
	put("sda/device/dh_state", "alua")
	put("sda/device/access_state", "standby")
	if path := read().Maps[0].Paths[0]; path.Usable() || path.Checker != "standby" {
		t.Fatalf("a TUR-ready ALUA standby path was reported as usable: %+v", path)
	}
	put("sda/device/access_state", "active/non-optimized")
	if path := read().Maps[0].Paths[0]; !path.Usable() {
		t.Fatalf("an active non-optimized ALUA path was reported as unusable: %+v", path)
	}
	put("sda/diskseq", "11")
	if _, _, err := findMultipathTarget(read(), changed); !errors.Is(err, ErrMultipathChanged) {
		t.Fatalf("an old request targeted a reused Linux block device: %v", err)
	}
	duplicate := strings.ReplaceAll(daemon, `"sysfs":"nvme0n1"`, `"sysfs":"dm-2"`)
	plain, err := scanMultipath(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := mergeMultipath(&plain, dir, boot, []byte(duplicate)); !errors.Is(err, ErrMultipathUnavailable) {
		t.Fatalf("accepted conflicting daemon maps for a kernel LUN: %v", err)
	}
}

func TestMultipathGuardsLastPathAndRecoversLostReply(t *testing.T) {
	path := MultipathPath{Name: "sda", Number: "8:0", Revision: strings.Repeat("a", 64),
		DMState: "active", DeviceState: "running", Checker: "ready"}
	other := MultipathPath{Name: "sdb", Number: "8:16", Revision: strings.Repeat("b", 64),
		DMState: "active", DeviceState: "running", Checker: "standby"}
	inventory := MultipathInventory{State: "available", Maps: []MultipathLUN{{
		WWID: "36005076303ffc56200000000000010aa", Name: "lun-one", Device: "dm-0", SizeBytes: 16 << 20,
		Managed: true, Paths: []MultipathPath{path, other},
	}}}
	change := MultipathPathChange{WWID: inventory.Maps[0].WWID, Path: path.Name, Revision: path.Revision, Action: "fail"}
	observe := func(context.Context) MultipathInventory { return inventory }
	sent := 0
	send := func(_ context.Context, command string) error {
		t.Helper()
		sent++
		if command != "fail path sda" {
			t.Fatalf("unexpected command %q", command)
		}
		inventory.Maps[0].Paths[0].DMState = "failed"
		return errors.New("CLI reply was lost")
	}
	if _, err := applyMultipathChange(t.Context(), change, observe, send); !errors.Is(err, ErrMultipathLastPath) || sent != 0 {
		t.Fatalf("a standby path was treated as a verified usable path: %v, sent %d", err, sent)
	}
	inventory.Maps[0].Paths[1].Checker = "ready"
	result, err := applyMultipathChange(t.Context(), change, observe, send)
	if err != nil || !result.Matches(change) || sent != 1 {
		t.Fatalf("the observed result did not recover the lost reply: %+v, %v, sent %d", result, err, sent)
	}
	replayed, err := applyMultipathChange(t.Context(), change, observe, send)
	if err != nil || replayed != result || sent != 1 {
		t.Fatalf("the saved state required a second CLI command: %+v, %v, sent %d", replayed, err, sent)
	}

	change.Action = "reinstate"
	changedPath := &inventory.Maps[0].Paths[0]
	changedPath.DMState, changedPath.Checker = "active", "faulty"
	if change.observed(*changedPath) {
		t.Fatal("an active device-mapper path with a faulty checker was reported as reinstated")
	}
	reinstated, err := applyMultipathChange(t.Context(), change, observe, func(_ context.Context, command string) error {
		if command != "reinstate path sda" {
			t.Fatalf("unexpected command %q", command)
		}
		changedPath.Checker = "ready"
		return nil
	})
	if err != nil || !reinstated.Matches(change) {
		t.Fatalf("did not recognize the verified reinstatement: %+v, %v", reinstated, err)
	}
}
