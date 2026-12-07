package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

func runVMOwnershipEnrollment(ctx context.Context) error {
	if os.Geteuid() != 0 {
		return errors.New("ownership enrollment requires root")
	}
	const maximum = 288 << 10
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, maximum+1))
	if err != nil || len(raw) > maximum {
		return errors.New("invalid ownership enrollment bundle")
	}
	defer clear(raw)
	var bundle cluster.OwnershipEnrollment
	defer func() { clear(bundle.ClientKey) }()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&bundle); err != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("invalid ownership enrollment bundle")
	}
	return compute.InstallVMOwnershipEnrollment(ctx, bundle)
}

func runVMOwnershipRegistration(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("vm-ownership-register", flag.ContinueOnError)
	vm := flags.String("vm", "", "UUID of the stopped VM")
	clusterID := flags.String("cluster", "", "Registered cluster UUID")
	revision := flags.String("revision", "", "Reviewed VM definition revision")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !compute.ValidID(*vm) || !compute.ValidID(*clusterID) || !compute.ValidMediaDigest(*revision) {
		return errors.New("provide a stopped VM, its cluster and its reviewed definition revision")
	}
	claim, err := compute.RegisterVMOwnership(ctx, *vm, *clusterID, *revision)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(claim)
}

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

func runVMOwnershipActivate(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("vm-ownership-activate", flag.ContinueOnError)
	var input compute.FailoverActivation
	flags.StringVar(&input.VM.ClusterID, "cluster", "", "Cluster UUID")
	flags.StringVar(&input.VM.ID, "vm", "", "VM UUID")
	flags.StringVar(&input.HandoffID, "handoff", "", "Completed fencing and ownership handoff UUID")
	flags.StringVar(&input.PreviousRevision, "previous-revision", "", "SHA-256 revision of the trusted source definition")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !input.Valid() {
		return compute.ErrFailoverDefinition
	}
	result, err := compute.ActivateTransferredVM(ctx, input)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
