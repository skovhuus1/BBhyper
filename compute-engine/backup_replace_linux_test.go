//go:build linux

package compute

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestBackupReplacementRecoversPublication(t *testing.T) {
	stopped := func(context.Context, string) (string, error) { return "stopped", nil }
	for _, interrupted := range []string{"before exchange", "after exchange", "after definition", "after cleanup", "unexpected stage"} {
		t.Run(interrupted, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			definitions := filepath.Join(root, "definitions")
			private := filepath.Join(root, "private")
			for _, dir := range []string{definitions, private} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			target := Definition{Version: Version, ID: NewID(), Name: "Existing VM", VCPUs: 1, MemoryMiB: 512, DiskGiB: 1}
			if err := Save(definitions, target); err != nil {
				t.Fatal(err)
			}
			guest, stage := backupReplacementPaths(private, target.ID)
			if err := os.Mkdir(guest, 0700); err != nil {
				t.Fatal(err)
			}
			disk := func(directory string) string { return filepath.Join(directory, "disk.qcow2") }
			if err := os.WriteFile(disk(guest), []byte("old system"), 0600); err != nil {
				t.Fatal(err)
			}
			request := strings.Repeat("a", 64)
			replacement, err := stageImportedDisk(ctx, target, request, stage, "", func(path string) (DiskConversion, error) {
				return DiskConversion{SourceFormat: "raw", VirtualBytes: 1 << 30}, os.WriteFile(disk(path), []byte("restored system"), 0600)
			})
			if err != nil {
				t.Fatal(err)
			}
			oldID, err := backupReplacementDirectoryID(guest)
			if err != nil {
				t.Fatal(err)
			}
			newID, err := backupReplacementDirectoryID(stage)
			if err != nil {
				t.Fatal(err)
			}
			journal := backupReplacement{Request: request, PreviousRevision: target.Revision(), RestoredRevision: replacement.Revision(),
				Previous: oldID, Restored: newID}
			journalName := backupReplacementName(target.ID)
			if err := writePrivateJobRecord(definitions, journalName, journal); err != nil {
				t.Fatal(err)
			}
			if _, err := changePowerWithDefinition(ctx, definitions, target.ID, PowerStart, nil); !errors.Is(err, ErrVMBackupReplacementInProgress) {
				t.Fatalf("interrupted publication did not fence startup: %v", err)
			}
			switch interrupted {
			case "unexpected stage":
				if err := os.Rename(stage, filepath.Join(private, "original-stage")); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(stage, 0700); err != nil {
					t.Fatal(err)
				}
			case "after exchange", "after definition", "after cleanup":
				if err := unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, guest, unix.RENAME_EXCHANGE); err != nil {
					t.Fatal(err)
				}
			}
			if interrupted == "after definition" || interrupted == "after cleanup" {
				if err := writeDefinition(definitions, replacement, true); err != nil {
					t.Fatal(err)
				}
			}
			if interrupted == "after cleanup" {
				if err := os.RemoveAll(stage); err != nil {
					t.Fatal(err)
				}
			}

			got, err := finishBackupReplacement(ctx, target.ID, definitions, guest, stage, journal, stopped)
			if interrupted == "unexpected stage" {
				bytes, readErr := os.ReadFile(disk(guest))
				if !errors.Is(err, ErrVMStateLayout) || readErr != nil || string(bytes) != "old system" {
					t.Fatalf("unrecognized state was mutated: %s (%v); %v", bytes, readErr, err)
				}
				if err := EnsureVMStorageMoveIdle(definitions, target.ID); !errors.Is(err, ErrVMBackupReplacementInProgress) {
					t.Fatalf("invalid stage did not stay fenced: %v", err)
				}
				return
			}
			if err != nil || got.Revision() != replacement.Revision() {
				t.Fatalf("recover publication: %+v, %v", got, err)
			}
			actualID, err := backupReplacementDirectoryID(guest)
			if err != nil || actualID != newID {
				t.Fatalf("recovery published the wrong disk tree: %+v, %v", actualID, err)
			}
			bytes, err := os.ReadFile(disk(guest))
			if err != nil || string(bytes) != "restored system" {
				t.Fatalf("restored disk: %s, %v", bytes, err)
			}
			if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("old disk was not cleaned after saving the definition: %v", err)
			}
			if err := EnsureVMStorageMoveIdle(definitions, target.ID); err != nil {
				t.Fatalf("successful replacement left the VM fenced: %v", err)
			}
			replay, err := completedBackupReplacement(ctx, definitions, private, target.ID, target.Revision(), request)
			if err != nil || replay.Revision() != replacement.Revision() {
				t.Fatalf("offline receipt after cleanup: %+v, %v", replay, err)
			}
			if _, err := completedBackupReplacement(ctx, definitions, private, target.ID, replacement.Revision(), request); !errors.Is(err, errBackupTargetChanged) {
				t.Fatalf("a different approval reused the offline receipt: %v", err)
			}
		})
	}
}
