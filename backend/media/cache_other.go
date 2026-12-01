//go:build !linux

package media

import "os"

func registerOwnedCache(_ *os.File, _ string) string { return "" }
func ownedCache(_ *os.File, _ string) (string, bool) { return "", false }
