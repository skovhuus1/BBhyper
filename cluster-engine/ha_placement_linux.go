//go:build linux

package cluster

import (
	"context"
	"crypto/x509"
	"fmt"
	"os"

	clientv3 "go.etcd.io/etcd/client/v3"
)

func ReportHostHAReadiness(ctx context.Context, report HAReadiness) error {
	if os.Geteuid() != 0 || !report.VM.valid() || !report.Destination.valid() {
		return ErrHAReadinessUnconfirmed
	}
	config, err := readHostOwnership(hostQuorumObserverDir, report.VM.ClusterID)
	if err != nil {
		return err
	}
	cert, err := x509.ParseCertificate(config.ClientCert.Certificate[0])
	if err != nil || cert.Subject.CommonName != report.Destination.NodeID {
		return ErrHostPresenceAuthorization
	}
	client, err := openAuthorizedQuorum(ctx, config, false)
	if err != nil {
		return err
	}
	defer client.Close()
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	granted, err := client.Grant(probe, haReadinessTTL)
	cancel()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrConsensusUnavailable, err)
	}
	if granted.ResponseHeader == nil || granted.ClusterId != config.ClusterID || granted.ID == clientv3.NoLease ||
		granted.TTL <= 0 || granted.TTL > haReadinessTTL {
		return ErrConsensusIdentity
	}
	return newOwnershipStore(client.KV, config.ClusterID).recordHAReadiness(ctx, report, granted.ID)
}

func ReadHostHAPlacement(ctx context.Context, vm VM) (HAPlacement, error) {
	return readHostHAPlacement(ctx, vm, false)
}

func ReadHostAutomaticHAPlacement(ctx context.Context, vm VM) (HAPlacement, error) {
	return readHostHAPlacement(ctx, vm, true)
}

func readHostHAPlacement(ctx context.Context, vm VM, automatic bool) (HAPlacement, error) {
	if !vm.valid() {
		return HAPlacement{}, ErrHAProtectionInvalid
	}
	store, client, _, err := openHAObserver(ctx, vm.ClusterID)
	if err != nil {
		return HAPlacement{}, err
	}
	defer client.Close()
	result, _, err := store.chooseHAPlacement(ctx, vm, automatic)
	return result, err
}
