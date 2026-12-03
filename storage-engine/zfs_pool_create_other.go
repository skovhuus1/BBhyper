//go:build !linux

package storage

import "context"

func readZFSPoolDisks(context.Context, map[string]bool) (ZFSPoolCandidates, error) {
	return ZFSPoolCandidates{}, ErrZFSPoolCreateUnsupported
}
