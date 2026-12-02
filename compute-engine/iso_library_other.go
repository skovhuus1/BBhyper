//go:build !linux

package compute

import (
	"context"
	"os"
)

func BrowseISO(context.Context, ISOLibraryRequest) (ISOLibraryResult, error) {
	return ISOLibraryResult{}, ErrISOStore
}

func OpenExternalISO(ExternalISO) (*os.File, error) { return nil, ErrISOStore }
