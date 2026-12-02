//go:build !linux

package compute

import (
	"context"
	"errors"
)

func ConvertDisk(context.Context, string, string, string) (DiskConversion, error) {
	return DiskConversion{}, errors.New("virtual disk conversion requires a Linux host")
}
