//go:build !linux

package network

import "context"

type GuestAddressMonitor struct{}

func (*GuestAddressMonitor) Run(context.Context) {}

func (*GuestAddressMonitor) Addresses(string, int, uint16) []string { return nil }
