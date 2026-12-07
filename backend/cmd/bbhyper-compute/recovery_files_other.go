//go:build !linux

package main

import (
	"context"
	"errors"
)

func recoveryDiskFiles(context.Context, []string) error {
	return errors.New("file recovery from a preserved disk requires Linux")
}
