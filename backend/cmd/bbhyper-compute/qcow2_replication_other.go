//go:build !linux

package main

import (
	"context"

	"virtualization-platform/compute-engine"
)

func localQCOW2Replication(context.Context, []string) error {
	return compute.ErrBackupJobUnavailable
}
