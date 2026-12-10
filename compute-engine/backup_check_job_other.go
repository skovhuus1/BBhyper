//go:build !linux

package compute

import (
	"context"

	"virtualization-platform/backup-engine"
)

func VMBackupCheckReady() bool       { return false }
func VMBackupRemoteCheckReady() bool { return false }

func RunBackupCheckFetch(context.Context, string) error { return ErrBackupJobUnavailable }

func RunRemoteBackupCheck(context.Context, string) error { return ErrBackupJobUnavailable }

func ReleaseBackupCheckDownload(context.Context, string) error { return ErrBackupJobUnavailable }

func DispatchBackupCheck(context.Context, string, backup.RestoreCheckRequest) (backup.RestoreCheckStatus, error) {
	return backup.RestoreCheckStatus{}, ErrBackupJobUnavailable
}

func RunBackupCheck(context.Context, string) error { return ErrBackupJobUnavailable }

func RunReplicaRestoreCheck(context.Context, string) error { return ErrBackupJobUnavailable }

func VMReplicaRestoreCheckReady() bool { return false }

func VMReplicaNetworkExerciseReady() bool { return false }

func DispatchReplicaRestoreCheck(context.Context, string, backup.ReplicaRestoreCheckRequest) (backup.ReplicaRestoreCheckStatus, error) {
	return backup.ReplicaRestoreCheckStatus{}, ErrBackupJobUnavailable
}

func DispatchReplicaNetworkExercise(context.Context, string, backup.ReplicaNetworkExerciseRequest) (backup.ReplicaNetworkExerciseStatus, error) {
	return backup.ReplicaNetworkExerciseStatus{}, ErrBackupJobUnavailable
}

func RunReplicaNetworkExercise(context.Context, string) error { return ErrBackupJobUnavailable }
