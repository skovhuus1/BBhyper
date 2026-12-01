//go:build !linux

package main

import (
	"errors"
	"flag"
)

func offlineNodeUpdate(*flag.FlagSet, []string, bool) error {
	return errors.New("offline node installation requires Linux")
}
