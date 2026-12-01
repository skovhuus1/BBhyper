//go:build !linux

package network

import (
	"context"
	"errors"
)

var errLinux = errors.New("BBHyper virtual switching requires a Linux host")

func Available(context.Context) bool { return false }

func CheckExistingSwitch(context.Context) error { return errLinux }

func PreparePort(context.Context, string, uint16, string) error { return errLinux }

func ReleasePort(context.Context, string) error { return errLinux }
