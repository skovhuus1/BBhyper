//go:build !linux

package compute

import (
	"context"
	"io"
)

func ControlRolloutMove(context.Context, RolloutMove) (RolloutMove, error) {
	return RolloutMove{}, ErrFailoverState
}
func StreamRollout(context.Context, RolloutMove, io.Reader, io.Writer) error { return ErrFailoverState }

func serveRolloutWriter(string, string, string, bool, uint32) (func(), error) {
	return nil, ErrFailoverState
}

func ControlReplicaRelease(context.Context, RolloutMove) (RolloutMove, error) {
	return RolloutMove{}, ErrFailoverState
}

func RuntimeCheckpoint(context.Context, string, string, string) error { return ErrFailoverState }

func BackupScratch(context.Context, []string) (string, error) { return "", ErrFailoverState }

func ReceiveCheckpoint(context.Context, RolloutMove, string) error { return ErrFailoverState }
func loadedCheckpoint(context.Context, string) bool                { return false }
