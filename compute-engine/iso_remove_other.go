//go:build !linux

package compute

import (
	"context"
	"os"
)

func RemoveLibraryISO(context.Context, ExternalISO, func(os.FileInfo) error) (bool, error) {
	return false, ErrISOStore
}
