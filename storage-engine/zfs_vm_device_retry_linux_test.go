//go:build linux && (amd64 || arm64)

package storage

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestVMVolumeWaitsForUpdatedDeviceLink(t *testing.T) {
	checked, err := os.CreateTemp(t.TempDir(), "verified-volume-*")
	if err != nil {
		t.Fatal(err)
	}
	defer checked.Close()
	attempts := 0
	result, err := waitForVMVolumePath(t.Context(), func() (*os.File, error) {
		attempts++
		switch attempts {
		case 1:
			return nil, ErrVMVolumeChanged
		case 2:
			return nil, os.ErrNotExist
		default:
			return checked, nil
		}
	})
	if err != nil || result != checked || attempts != 3 {
		t.Fatalf("the updated device was not observed: attempts=%d file=%v err=%v", attempts, result, err)
	}

	attempts = 0
	_, err = waitForVMVolumePath(t.Context(), func() (*os.File, error) {
		attempts++
		return nil, os.ErrPermission
	})
	if !errors.Is(err, os.ErrPermission) || attempts != 1 {
		t.Fatalf("permission failures must be returned immediately: attempts=%d err=%v", attempts, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	_, err = waitForVMVolumePath(ctx, func() (*os.File, error) {
		cancel()
		return nil, ErrVMVolumeChanged
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the device lookup continued after cancellation: %v", err)
	}
}
