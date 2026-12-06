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
		return errors.New("usage: bbhyper-compute cluster-ha <enable-heartbeat|host-presence|protection-source|protect|unprotect|protection|protections|outages|report-readiness|placement|admission|set-admission|recover|enable-activation|resume-activations|enable-failover|run-failover>")
	}
	var result any
	var err error
	switch {
	case len(args) == 1 && args[0] == "enable-heartbeat":
		result, err = compute.EnableLocalHostHeartbeat(ctx)
	case len(args) == 2 && args[0] == "host-presence" && compute.ValidID(args[1]):
		result, err = cluster.ObserveLocalHostPresence(ctx, args[1])
	case len(args) == 2 && args[0] == "protection-source":
		result, err = compute.ObserveLocalHAProtectionSource(ctx, args[1])
	case len(args) == 3 && args[0] == "protection":
		result, err = cluster.ReadHostHAProtection(ctx, cluster.VM{ClusterID: args[1], ID: args[2]})
	case len(args) == 2 && args[0] == "protections":
		result, err = cluster.ListHostHAProtection(ctx, args[1])
	case len(args) == 2 && args[0] == "outages":
		result, err = cluster.ObserveHostHAOutages(ctx, args[1])
	case len(args) == 1 && args[0] == "enable-activation":
		err = compute.EnableLocalHAActivation(ctx)
		result = err == nil
	case len(args) == 1 && args[0] == "resume-activations":
		result, err = compute.ResumeHAActivations(ctx)
	case len(args) == 1 && args[0] == "enable-failover":
		err = compute.EnableLocalHAFailover(ctx)
		result = err == nil
	case len(args) == 1 && args[0] == "run-failover":
		result, err = compute.RunHAFailover(ctx)
	case len(args) == 3 && args[0] == "report-readiness":
		result, err = compute.ReportLocalHAReadiness(ctx, cluster.VM{ClusterID: args[1], ID: args[2]})
	case len(args) == 3 && args[0] == "placement":
		result, err = cluster.ReadHostHAPlacement(ctx, cluster.VM{ClusterID: args[1], ID: args[2]})
	case len(args) == 2 && args[0] == "admission":
		result, err = compute.ObserveLocalHAAdmission(ctx, args[1])
	case args[0] == "set-admission":
		result, err = changeHAAdmission(ctx, args[1:])
	case args[0] == "recover":
		result, err = recoverHA(ctx, args[1:])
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
	var automatic bool
	if mode == "protect" {
		flags.BoolVar(&automatic, "authorize-automatic-fencing", false,
			"Allow HA to power off the source host and interrupt its guests without manual intervention")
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
		var source compute.HAProtectionSource
		if err := decodeQuorumCommand(os.Stdin, &source, 32<<10); err != nil {
			return cluster.HAProtection{}, err
		}
		plan, err := source.Plan(destinations)
		if err != nil {
			return cluster.HAProtection{}, err
		}
		plan.Automatic = automatic
		request.VM, request.Plan = plan.Source.VM, &plan
	}
	return compute.ChangeLocalHAProtection(ctx, request)
}

func changeHAAdmission(ctx context.Context, args []string) (cluster.HAAdmission, error) {
	flags := flag.NewFlagSet("cluster-ha set-admission", flag.ContinueOnError)
	var request cluster.HAAdmissionChange
	flags.StringVar(&request.ClusterID, "cluster", "", "BBHyper cluster UUID")
	flags.StringVar(&request.OperationID, "operation", "", "Persistent operation UUID")
	flags.Uint64Var(&request.ExpectedGeneration, "expect-generation", 0, "Current admission policy generation")
	disable := flags.Bool("disable", false, "Disable the active reserve policy")
	if err := flags.Parse(args); err != nil {
		return cluster.HAAdmission{}, err
	}
	if flags.NArg() != 0 || !request.Valid() || os.Geteuid() != 0 {
		return cluster.HAAdmission{}, cluster.ErrHAAdmissionInvalid
	}
	if !*disable {
		var plan cluster.HAAdmissionPlan
		if err := decodeQuorumCommand(os.Stdin, &plan, 128<<10); err != nil {
			return cluster.HAAdmission{}, err
		}
		request.Plan = &plan
	}
	return compute.ChangeLocalHAAdmission(ctx, request)
}

func recoverHA(ctx context.Context, args []string) (compute.FailoverActivationResult, error) {
	flags := flag.NewFlagSet("cluster-ha recover", flag.ContinueOnError)
	var request compute.HAFailoverRecovery
	flags.StringVar(&request.VM.ClusterID, "cluster", "", "BBHyper cluster UUID")
	flags.StringVar(&request.VM.ID, "vm", "", "VM UUID")
	flags.StringVar(&request.ApprovalID, "approval", "", "The active HA policy operation UUID")
	flags.StringVar(&request.HandoffID, "handoff", "", "Persistent UUID for this handoff")
	flags.BoolVar(&request.RequirePlacement, "require-placement", false, "Require a fresh quorum-confirmed destination selection")
	confirm := flags.Bool("confirm-power-off", false, "Allow forced power-off of the previous physical host")
	if err := flags.Parse(args); err != nil {
		return compute.FailoverActivationResult{}, err
	}
	if flags.NArg() != 0 || !request.Valid() || !*confirm {
		return compute.FailoverActivationResult{}, errors.New("provide the cluster, VM, HA approval, handoff id and --confirm-power-off")
	}
	return compute.RecoverApprovedVM(ctx, request)
}
