//go:build !linux

package storage

import "os"

func FileBlockBacking(os.FileInfo) *BlockBacking { return nil }
func blockBackingForPath(string) *BlockBacking   { return nil }
