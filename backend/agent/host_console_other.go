//go:build !linux

package agent

import (
	"context"
	"errors"
)

func NewHostConsole(context.Context) (HostConsoleDial, error) { return nil, nil }

func PrepareHostConsole(context.Context) error { return errors.New("host consoles require Linux") }

func ServeHostConsole() error { return errors.New("host consoles require Linux") }
