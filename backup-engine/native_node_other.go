//go:build !linux

package backup

import "context"

func ConfigureNativeBackupNode(NativeBackupNodeCommand) (NativeBackupNodeState, error) {
	return NativeBackupNodeState{}, ErrNativeBackupNode
}

func RunNativeBackupNode(context.Context) error { return ErrNativeBackupNode }

func CheckNativeBackupNode() error { return ErrNativeBackupNode }
