//go:build !linux

package compute

import (
	"context"
	"errors"
)

func WatchGuest(context.Context, string, []byte) error { return errors.New("requires Linux") }
