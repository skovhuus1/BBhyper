//go:build !linux

package compute

import (
	"context"
	"errors"
)

func cleanSystemdVMState(context.Context, string) error {
	return errors.New("systemd state cleanup is available only on Linux")
}
