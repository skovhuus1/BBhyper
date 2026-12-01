//go:build !linux

package agent

import (
	"context"
	"errors"
	"net"
)

func (Linux) OpenSerial(context.Context, string) (net.Conn, error) {
	return nil, errors.New("native VM serial consoles require Linux")
}
