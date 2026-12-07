//go:build linux

package cluster

import (
	"context"
	"crypto/x509"
	"errors"
	"os"
	"strings"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// ReserveLocalHostRestart is called after the update service has sealed guest
// startup and verified the host's workloads are stopped on this Linux boot.
func ReserveLocalHostRestart(ctx context.Context, node NodeBoot, operation string) error {
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	client, clusterID, cluster, err := openLocalHostRestart(probe, node, operation)
	if err != nil {
		return err
	}
	defer client.Close()
	return reserveHostRestartGuard(probe, client, cluster, clusterID, node, operation, plannedHostRestartTTL)
}

func CancelLocalHostRestart(ctx context.Context, node NodeBoot, operation string) error {
	probe, cancel := context.WithTimeout(ctx, hostPresenceProbe)
	defer cancel()
	client, clusterID, cluster, err := openLocalHostRestart(probe, node, operation)
	if err != nil {
		return err
	}
	defer client.Close()
	return cancelHostRestartGuard(probe, client.KV, cluster, clusterID, node, operation)
}

func openLocalHostRestart(ctx context.Context, node NodeBoot, operation string) (*clientv3.Client, string, uint64, error) {
	if os.Geteuid() != 0 || !node.valid() || !uuidPattern.MatchString(operation) {
		return nil, "", 0, ErrHostRestartGuard
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || strings.TrimSpace(string(boot)) != node.BootID {
		return nil, "", 0, errors.Join(ErrHostRestartGuard, err)
	}
	clusterID, config, err := loadHostOwnership(hostHeartbeatOwnership, "")
	if err != nil || len(config.ClientCert.Certificate) == 0 {
		return nil, "", 0, errors.Join(ErrHostRestartGuard, err)
	}
	cert, err := x509.ParseCertificate(config.ClientCert.Certificate[0])
	if err != nil || cert.Subject.CommonName != node.NodeID {
		return nil, "", 0, ErrHostPresenceAuthorization
	}
	client, err := openHostPresence(ctx, config)
	return client, clusterID, config.ClusterID, err
}
