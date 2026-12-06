package compute

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"virtualization-platform/cluster-engine"
)

func TestLiveMigrationTLSBindsHandoffAndKey(t *testing.T) {
	move := cluster.Handoff{
		ID: NewID(), LiveMigration: true,
		Previous: cluster.Claim{VM: cluster.VM{ClusterID: NewID(), ID: NewID()}, Generation: 1,
			Owner: cluster.NodeBoot{NodeID: NewID(), BootID: NewID()}},
		Destination: cluster.NodeBoot{NodeID: NewID(), BootID: NewID()},
	}
	source := LiveMigrationVMRequest{Handoff: move, DefinitionRevision: strings.Repeat("a", 64), Invocation: strings.Repeat("b", 32)}
	target := source
	target.Invocation = strings.Repeat("c", 32)
	sender, receiver := newMigrationTLSFixture(t, source, target)
	sourceRequest, targetRequest := sender.Request(), receiver.Request()
	if !sourceRequest.ValidFor(source, false) || !targetRequest.ValidFor(target, true) {
		t.Fatal("generated requests failed validation")
	}
	for _, change := range []struct {
		name   string
		update func(*LiveMigrationTLSRequest)
	}{
		{"role", func(r *LiveMigrationTLSRequest) { r.Receiving = false }},
		{"handoff", func(r *LiveMigrationTLSRequest) { r.VM.Handoff.ID = NewID() }},
		{"boot", func(r *LiveMigrationTLSRequest) { r.VM.Handoff.Destination.BootID = NewID() }},
		{"configuration", func(r *LiveMigrationTLSRequest) { r.VM.DefinitionRevision = strings.Repeat("d", 64) }},
		{"invocation", func(r *LiveMigrationTLSRequest) { r.VM.Invocation = strings.Repeat("e", 32) }},
		{"signature", func(r *LiveMigrationTLSRequest) { r.CSR[len(r.CSR)-1] ^= 0x01 }},
	} {
		t.Run(change.name, func(t *testing.T) {
			modified := receiver.Request()
			change.update(&modified)
			if modified.ValidFor(modified.VM, modified.Receiving) {
				t.Fatal("accepted a modified request")
			}
			if _, _, err := SignLiveMigrationTLS(sourceRequest, modified); !errors.Is(err, ErrLiveMigrationTLSIdentity) {
				t.Fatalf("signed a modified request: %v", err)
			}
		})
	}
	sourceSigned, targetSigned, err := SignLiveMigrationTLS(sourceRequest, targetRequest)
	if err != nil {
		t.Fatal(err)
	}
	private := t.TempDir()
	root, err := os.OpenRoot(private)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := receiver.writeCredentials(root, sourceSigned); !errors.Is(err, ErrLiveMigrationTLSIdentity) {
		t.Fatalf("installed the opposite role's certificate: %v", err)
	}
	_, sameInvocationDifferentKey := newMigrationTLSFixture(t, source, target)
	if err := sameInvocationDifferentKey.writeCredentials(root, targetSigned); !errors.Is(err, ErrLiveMigrationTLSIdentity) {
		t.Fatalf("installed another host key's certificate: %v", err)
	}
	_, otherSigned, err := SignLiveMigrationTLS(sourceRequest, targetRequest)
	if err != nil {
		t.Fatal(err)
	}
	otherSigned.Certificate = targetSigned.Certificate
	if err := receiver.writeCredentials(root, otherSigned); !errors.Is(err, ErrLiveMigrationTLSIdentity) {
		t.Fatalf("installed a certificate from another session CA: %v", err)
	}
	if files, err := os.ReadDir(private); err != nil || len(files) != 0 {
		t.Fatalf("a rejected certificate left files behind: %v, %v", files, err)
	}
	if err := receiver.writeCredentials(root, targetSigned); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(private, "server-key.pem")); err != nil {
		t.Fatal(err)
	}
	if err := receiver.writeCredentials(root, targetSigned); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrote an existing credential directory: %v", err)
	}
}

func newMigrationTLSFixture(t *testing.T, source, target LiveMigrationVMRequest) (*LiveMigrationTLSIdentity, *LiveMigrationTLSIdentity) {
	t.Helper()
	sender, err := NewLiveMigrationTLSIdentity(source, false)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := NewLiveMigrationTLSIdentity(target, true)
	if err != nil {
		t.Fatal(err)
	}
	return sender, receiver
}
