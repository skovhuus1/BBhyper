package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

func runClusterHA(ctx context.Context, args []string) error {
	var state cluster.HostPresence
	var err error
	switch {
	case len(args) == 1 && args[0] == "enable-heartbeat":
		state, err = compute.EnableLocalHostHeartbeat(ctx)
	case len(args) == 2 && args[0] == "host-presence" && compute.ValidID(args[1]):
		state, err = cluster.ObserveLocalHostPresence(ctx, args[1])
	default:
		return errors.New("usage: bbhyper-compute cluster-ha <enable-heartbeat|host-presence NODE-UUID>")
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(state)
}
