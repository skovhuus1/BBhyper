//go:build !linux

package compute

import (
	"context"
	"errors"
)

func WithDefinitionLock(context.Context, string, bool, func() error) error {
	return errors.New("definition locking requires Linux")
}
