//go:build !linux

package update

import (
	"context"
	"errors"
)

func ReadQuorumRuntime(context.Context, string, string) ([]byte, error) {
	return nil, errors.New("quorum runtime import requires Linux")
}
