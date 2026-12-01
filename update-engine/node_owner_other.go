//go:build !linux

package update

import "os"

func nodeOwner(os.FileInfo) (uid, gid uint32) { return 0, 0 }
