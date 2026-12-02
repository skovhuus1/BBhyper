//go:build !linux

package main

import (
	"context"
	"errors"
)

func runLocalConsole(context.Context) error {
	return errors.New("the BBHyper console requires a Linux terminal")
}
