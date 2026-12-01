//go:build !linux

package agent

import (
	"context"
	"errors"
)

func readDisks(context.Context) ([]Disk, error) {
	return nil, errors.New("disk inventory requires Linux")
}
