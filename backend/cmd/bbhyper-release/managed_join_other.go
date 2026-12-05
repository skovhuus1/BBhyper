//go:build !linux

package main

import (
	"errors"
	"flag"
)

func managedJoinCommand(_ *flag.FlagSet, _ []string, _ string) error {
	return errors.New("applying a management join profile requires an installed BBHyper Linux host")
}
