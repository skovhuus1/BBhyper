//go:build !linux

package compute

import (
	"context"
	"errors"
)

func ExportLocalVM(context.Context, string, string) (VMExport, error) {
	return VMExport{}, errors.New("VM export requires a Linux host")
}
