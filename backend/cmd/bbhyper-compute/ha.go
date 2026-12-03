package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

func runClusterHA(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: bbhyper-compute cluster-ha <enable-heartbeat|host-presence|protect|unprotect|protection|protections|outages>")
	}
	var result any
	var err error
	switch {
	case len(args) == 1 && args[0] == "enable-heartbeat":
		result, err = compute.EnableLocalHostHeartbeat(ctx)
	case len(args) == 2 && args[0] == "host-presence" && compute.ValidID(args[1]):
		result, err = cluster.ObserveLocalHostPresence(ctx, args[1])
	case len(args) == 3 && args[0] == "protection":
		result, err = cluster.ReadHostHAProtection(ctx, cluster.VM{ClusterID: args[1], ID: args[2]})
	case len(args) == 2 && args[0] == "protections":
		result, err = cluster.ListHostHAProtection(ctx, args[1])
	case len(args) == 2 && args[0] == "outages":
		result, err = cluster.ObserveHostHAOutages(ctx, args[1])
	case args[0] == "protect", args[0] == "unprotect":
		result, err = changeHAProtection(ctx, args)
	default:
		return errors.New("invalid BBHyper HA command or arguments")
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func changeHAProtection(ctx context.Context, args []string) (cluster.HAProtection, error) {
	mode := args[0]
	flags := flag.NewFlagSet("cluster-ha "+mode, flag.ContinueOnError)
	var request cluster.HAProtectionChange
	flags.StringVar(&request.OperationID, "operation", "", "Persistent operation UUID")
	flags.Uint64Var(&request.ExpectedGeneration, "expect-generation", 0, "Current protection generation, or 0 for an unregistered VM")
	var destinations []string
	if mode == "protect" {
		flags.Func("destination", "Approved destination node UUID, repeat in preference order", func(value string) error {
			destinations = append(destinations, value)
			return nil
		})
	} else {
		flags.StringVar(&request.VM.ClusterID, "cluster", "", "BBHyper cluster UUID")
		flags.StringVar(&request.VM.ID, "vm", "", "VM UUID")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return cluster.HAProtection{}, err
	}
	if flags.NArg() != 0 || !compute.ValidID(request.OperationID) || os.Geteuid() != 0 {
		return cluster.HAProtection{}, cluster.ErrHAProtectionInvalid
	}
	if mode == "protect" {
		var definition compute.Definition
		if err := decodeQuorumCommand(os.Stdin, &definition, 32<<10); err != nil {
			return cluster.HAProtection{}, err
		}
		plan, err := compute.HAPlanForDefinition(definition, destinations)
		if err != nil {
			return cluster.HAProtection{}, err
		}
		request.VM, request.Plan = plan.Source.VM, &plan
	}
	return compute.ChangeLocalHAProtection(ctx, request)
}
