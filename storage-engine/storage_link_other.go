//go:build !linux

package storage

import "errors"

func StorageLinkCommand([]string) error { return errors.New("Linux required") }
