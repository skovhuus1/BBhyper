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

func runVMOwnershipHandoff(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("vm-ownership-handoff", flag.ContinueOnError)
	var previous cluster.Claim
	flags.StringVar(&previous.VM.ClusterID, "cluster", "", "Cluster UUID")
	flags.StringVar(&previous.VM.ID, "vm", "", "VM UUID")
	flags.StringVar(&previous.Owner.NodeID, "previous-node", "", "Current owner node UUID")
	flags.StringVar(&previous.Owner.BootID, "previous-boot", "", "Current owner's Linux boot UUID")
	flags.Uint64Var(&previous.Generation, "previous-generation", 0, "Current ownership generation")
	handoff := flags.String("handoff", "", "Persistent UUID for this handoff")
	confirm := flags.Bool("confirm-power-off", false, "Allow forced power-off of the previous physical host")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !previous.Valid() || !compute.ValidID(*handoff) || !*confirm {
		return errors.New("provide the exact previous claim, handoff id and --confirm-power-off")
	}
	claim, err := compute.TransferVMOwnership(ctx, *handoff, previous)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(claim)
}
