//go:build !linux

package main

import (
	"context"
	"errors"
)

func runVMAutostart(context.Context, []string) error {
	return errors.New("VM host startup requires a Linux host")
}

func recordHostVMStart(string) {}
