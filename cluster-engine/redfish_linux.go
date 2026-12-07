//go:build linux

package cluster

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// TransferRedfishClaim powers off the registered source before committing the
// handoff. Its caller identifies the local destination boot and separately
// checks the availability of the disks required by the VM.
func TransferRedfishClaim(ctx context.Context, ownershipDir, fencingDir string, move Handoff) (Claim, error) {
	if os.Geteuid() != 0 {
		return Claim{}, errors.New("Redfish fencing requires root on the destination")
	}
	if !move.valid() || move.Previous.Owner.NodeID == move.Destination.NodeID {
		return Claim{}, ErrOwnershipConflict
	}
	config, err := readHostOwnership(ownershipDir, move.Previous.VM.ClusterID)
	if err != nil {
		return Claim{}, err
	}
	store, closeStore, err := OpenOwnershipStore(ctx, config)
	if err != nil {
		return Claim{}, err
	}
	defer closeStore()
	current, err := store.Observe(ctx, move.Previous.VM)
	if err != nil {
		return Claim{}, err
	}
	if current.completed(move) {
		return current.Claim, nil
	}
	if current.Claim != move.Previous || (current.Pending != nil && !move.matchesPending(*current.Pending) && !move.replacesAutomaticDestination(*current.Pending)) {
		return Claim{}, ErrOwnershipConflict
	}
	fencer, err := readRedfishFencer(fencingDir, store, move)
	if err != nil {
		return Claim{}, err
	}
	defer fencer.client.CloseIdleConnections()
	if move.HAApproval != "" {
		if err := store.reserveHAHandoff(ctx, move); err != nil {
			return Claim{}, err
		}
	}
	return store.Transfer(ctx, move, fencer)
}

func readRedfishFencer(directory string, store *OwnershipStore, move Handoff) (*redfishFencer, error) {
	if store == nil || !move.valid() || move.Previous.Owner.NodeID == move.Destination.NodeID {
		return nil, ErrOwnershipConflict
	}
	client, err := readRedfishClient(directory, move.Previous.VM.ClusterID, move.Previous.Owner.NodeID)
	if err != nil {
		return nil, err
	}
	return &redfishFencer{redfishClient: client, store: store, handoff: move}, nil
}

func readRedfishClient(directory, clusterID, node string) (*redfishClient, error) {
	if !uuidPattern.MatchString(node) || !uuidPattern.MatchString(clusterID) {
		return nil, ErrOwnershipConfiguration
	}
	fd, err := openOwnershipDirectory(directory)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	raw, err := readOwnershipFile(fd, node+".json", 8<<10)
	if err != nil {
		return nil, err
	}
	var target redfishTarget
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&target); err != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, ErrOwnershipConfiguration
	}
	ca, err := readOwnershipFile(fd, node+"-ca.pem", 64<<10)
	if err != nil {
		return nil, err
	}
	trust := x509.NewCertPool()
	if !trust.AppendCertsFromPEM(ca) {
		return nil, ErrOwnershipConfiguration
	}
	secret, err := readOwnershipFile(fd, node+"-password", 4098)
	if err != nil {
		return nil, err
	}
	defer clear(secret)
	password := strings.TrimSuffix(strings.TrimSuffix(string(secret), "\n"), "\r")
	return newRedfishClient(clusterID, target, trust, password)
}
