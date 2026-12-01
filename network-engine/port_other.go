//go:build !linux

package network

import (
	"context"
	"errors"
)

var errLinux = errors.New("BBHyper virtual switching requires a Linux host")

func Available(context.Context) bool { return false }

func CheckExistingSwitch(context.Context) error { return errLinux }

func HasVLANPort(context.Context, uint16) (bool, error) { return false, errLinux }

func WithGroupLock(context.Context, string, func() error) error { return errLinux }

func PreparePort(context.Context, string, uint16, string, string) error { return errLinux }

func ReleasePort(context.Context, string) error { return errLinux }
