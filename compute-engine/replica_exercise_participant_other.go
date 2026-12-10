//go:build !linux

package compute

import (
	"context"
	"net"
)

func VMReplicaExerciseParticipantReady() bool { return false }

func OpenReplicaExerciseParticipant(context.Context, string) (net.Conn, error) {
	return nil, ErrBackupJobUnavailable
}

func RunReplicaExerciseParticipant(context.Context, string) error { return ErrBackupJobUnavailable }
