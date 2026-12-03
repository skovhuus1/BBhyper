//go:build !linux

package main

import (
	"errors"
	"flag"
)

func offlineNodeUpdate(*flag.FlagSet, []string, bool) error {
	return errors.New("offline node installation requires Linux")
}

func bootNodeUpdateCommand(*flag.FlagSet, []string) error {
	return errors.New("boot updates require a Linux BBHyper node")
}

func hostRestartCommand(*flag.FlagSet, []string) error {
	return errors.New("host restarts require a Linux BBHyper node")
}

func installBootstrap(*flag.FlagSet, []string) error {
	return errors.New("bootstrap application installation requires Linux")
}

func installDependencies(*flag.FlagSet, []string) error {
	return errors.New("offline Debian dependency installation requires Linux")
}

func receiveDependencies(*flag.FlagSet, []string) error {
	return errors.New("offline Debian dependency installation requires Linux")
}

func activateBootstrap(*flag.FlagSet, []string) error {
	return errors.New("managed node activation requires Linux")
}
