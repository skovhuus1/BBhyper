package compute

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestMonitorReconnectsBeforeNegotiation(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "qmp.sock")
	server, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if err := server.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	fixture := make(chan error, 1)
	go func() {
		fixture <- func() error {
			stale, err := server.AcceptUnix()
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(stale, `{"event":"BALLOON_CHANGE","data":{"actual":268435456}}`)
			_ = stale.Close()
			if err != nil {
				return err
			}

			conn, err := server.AcceptUnix()
			if err != nil {
				return err
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
				return err
			}
			if _, err := fmt.Fprintln(conn, `{"QMP":{"version":{"qemu":{"major":10,"minor":0,"micro":0},"package":""},"capabilities":[]}}`); err != nil {
				return err
			}
			decoder, encoder := json.NewDecoder(conn), json.NewEncoder(conn)
			var command qmpRequest
			if err := decoder.Decode(&command); err != nil {
				return err
			}
			if command.Command != "qmp_capabilities" {
				return fmt.Errorf("unexpected negotiation command %q", command.Command)
			}
			if err := encoder.Encode(map[string]any{"return": struct{}{}, "id": command.ID}); err != nil {
				return err
			}
			if err := decoder.Decode(&command); err != nil {
				return err
			}
			if command.Command != "stop" {
				return fmt.Errorf("unexpected VM command %q", command.Command)
			}
			return encoder.Encode(map[string]any{"error": map[string]string{"class": "GenericError"}, "id": command.ID})
		}()
	}()
	var rejection qmpRejection
	if err := Apply(t.Context(), socket, "pause"); !errors.As(err, &rejection) || rejection.command != "stop" {
		t.Errorf("expected the VM command rejection after negotiation, got %v", err)
	}
	if err := <-fixture; err != nil {
		t.Fatal(err)
	}
}
