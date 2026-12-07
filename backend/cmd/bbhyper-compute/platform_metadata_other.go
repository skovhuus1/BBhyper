//go:build !linux

package main

import (
	"context"
	"errors"
)

func platformMetadata(context.Context, []string) error {
	return errors.New("BBHyper platform metadata requires a Linux host")
}
