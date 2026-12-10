//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/storage-engine"
)

func LocalReplicationReady() bool { return false }

func LocalQCOW2ReplicationReady() bool { return false }

func DispatchLocalReplication(context.Context, string, LocalReplicationSpec) (LocalReplicationStatus, error) {
	return LocalReplicationStatus{}, ErrBackupJobUnavailable
}

func RunLocalReplicationJob(context.Context, string) error { return ErrBackupJobUnavailable }

func WithLocalReplicaLock(context.Context, string, func() error) error {
	return ErrBackupJobUnavailable
}

func PrepareLocalSystemDiskReplication(context.Context, *storage.LocalVMReplication, string) (string, error) {
	return "", ErrBackupJobUnavailable
}
