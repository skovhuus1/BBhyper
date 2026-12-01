//go:build !linux

package agent

import (
	"context"
	"errors"
	"net"
)

func (Linux) OpenConsole(context.Context, string, ConsoleKind) (net.Conn, error) {
	return nil, errors.New("native VM consoles require Linux")
}
