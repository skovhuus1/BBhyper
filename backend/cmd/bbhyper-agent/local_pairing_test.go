package main

import (
	"os"
	"path/filepath"
	"testing"
	"virtualization-platform/backend/agent"
)

func TestLocalPairingRequiresMatchingReceipt(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "pending")
	var state agent.LocalPairingState
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("binding.json", `{"LaunchID":"ea05f819-3564-4af4-844b-77ce4b943097","Address":"192.0.2.12","Origin":"https://192.0.2.10"}`)
	if err := readPairingState(&state, dir, profile); err != nil || state.State != "waiting" {
		t.Fatal("unconfirmed binding")
	}
	write("enrolled.json", `{"LaunchID":"old","hostId":"5f1188d7-6ea9-4adf-9f4f-867860a85efa"}`)
	if err := readPairingState(&state, dir, profile); err == nil {
		t.Fatal("accepted another join receipt")
	}
	write("enrolled.json", `{"LaunchID":"ea05f819-3564-4af4-844b-77ce4b943097","hostId":"5f1188d7-6ea9-4adf-9f4f-867860a85efa"}`)
	if err := readPairingState(&state, dir, profile); err != nil || state.State != "connected" || state.Origin != "https://192.0.2.10" {
		t.Fatal("missing confirmation")
	}
}
