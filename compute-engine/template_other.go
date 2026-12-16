//go:build !linux

package compute

import (
	"context"
	"errors"
)

func Template(context.Context, []string) error { return errors.New("requires Linux") }
