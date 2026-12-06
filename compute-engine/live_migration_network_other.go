//go:build !linux

package compute

import (
	"context"
	"syscall"
)

func migrationSocketControl(device string) func(string, string, syscall.RawConn) error {
	if device == "" {
		return nil
	}
	return func(string, string, syscall.RawConn) error { return ErrLiveMigrationNetworkAddress }
}

type LiveMigrationNetworkProbe struct{}

func (*LiveMigrationNetworkProbe) Offer() LiveMigrationPeerOffer { return LiveMigrationPeerOffer{} }

func (*LiveMigrationNetworkProbe) Wait(context.Context) error { return ErrLiveMigrationNetworkAddress }

func ListenLiveMigrationNetwork(context.Context, LiveMigrationNetworkCheck) (*LiveMigrationNetworkProbe, error) {
	return nil, ErrLiveMigrationNetworkAddress
}

func CheckLiveMigrationNetwork(context.Context, LiveMigrationNetworkCheck, LiveMigrationPeerOffer) error {
	return ErrLiveMigrationNetworkAddress
}

func LiveMigrationNetworkEndpoints(context.Context) ([]LiveMigrationNetworkEndpoint, error) {
	return nil, ErrLiveMigrationNetworkAddress
}
