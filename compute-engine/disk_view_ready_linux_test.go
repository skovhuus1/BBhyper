//go:build linux

package compute

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

func TestWaitDiskView(t *testing.T) {
	for _, ready := range []bool{false, true} {
		socket := filepath.Join(t.TempDir(), "nbd.sock")
		listener, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		serverError := errors.New("test disk view exited")
		go func() {
			connection, err := listener.Accept()
			if err != nil {
				done <- err
				return
			}
			if ready {
				var greeting [8]byte
				binary.BigEndian.PutUint64(greeting[:], nbdGreetingMagic)
				_, err := connection.Write(greeting[:])
				if err != nil {
					done <- err
				}
			} else {
				done <- serverError
			}
			_ = connection.Close()
		}()
		err = waitGuestFilesystemView(t.Context(), socket, done, bytes.NewBufferString("test diagnostics"))
		_ = listener.Close()
		if ready && err != nil || !ready && (err == nil || !strings.Contains(err.Error(), serverError.Error())) {
			t.Fatalf("readiness with greeting=%t: %v", ready, err)
		}
	}
}
