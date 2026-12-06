//go:build !linux

package update

func ObserveGuestRestart(string) (*GuestRestartWitness, error) { return nil, nil }
