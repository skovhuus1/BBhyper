package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"time"

	"virtualization-platform/network-engine"
)

func manageSharedLAN(ctx context.Context, args []string) error {
	usage := errors.New("usage: bbhyper-compute network shared-lan status | preview --vlan N | apply --vlan N --revision HASH | confirm ID | rollback ID")
	if len(args) == 0 {
		return usage
	}
	ctx, cancel := context.WithTimeout(ctx, 85*time.Second)
	defer cancel()
	var result any
	var err error
	switch args[0] {
	case "boot", "watchdog":
		if len(args) != 1 {
			return usage
		}
		if args[0] == "boot" {
			return network.PrepareSharedLANBoot(ctx)
		}
		return network.WatchSharedLAN(ctx)
	case "status":
		if len(args) != 1 {
			return usage
		}
		result, err = network.GetSharedLANState(ctx)
	case "confirm", "rollback":
		if len(args) != 2 {
			return usage
		}
		if args[0] == "confirm" {
			result, err = network.ConfirmSharedLAN(ctx, args[1])
		} else {
			result, err = network.RollbackSharedLAN(ctx, args[1])
		}
	case "preview", "apply":
		flags := flag.NewFlagSet("network shared-lan "+args[0], flag.ContinueOnError)
		vlan := flags.Uint("vlan", 0, "Access VLAN for the shared LAN port group")
		var revision string
		if args[0] == "apply" {
			flags.StringVar(&revision, "revision", "", "Revision from the shared LAN preview")
		}
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *vlan < 2 || *vlan > network.MaxVLAN {
			return errors.New("provide a valid shared LAN port group VLAN")
		}
		if args[0] == "preview" {
			result, err = network.PreviewSharedLAN(ctx, uint16(*vlan))
		} else {
			result, err = network.ApplySharedLAN(ctx, uint16(*vlan), revision)
		}
	default:
		return usage
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
