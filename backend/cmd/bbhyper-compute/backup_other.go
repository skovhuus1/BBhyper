//go:build !linux

package main

import (
	"context"
	"errors"
)

func runBackup(context.Context, []string) error {
	return errors.New("local VM backup requires Linux")
}
