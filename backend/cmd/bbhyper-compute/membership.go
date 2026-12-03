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

func runClusterMembership(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: bbhyper-compute cluster-membership <list|add-learner|promote-learner|remove> [options]")
	}
	flags := flag.NewFlagSet("cluster-membership "+args[0], flag.ContinueOnError)
	clusterID := flags.String("cluster", "", "Registered cluster UUID")
	var action cluster.MembershipAction
	action.Kind = args[0]
	var confirmed *bool
	switch action.Kind {
	case "list":
	case cluster.AddLearner:
		flags.StringVar(&action.PeerURL, "peer", "", "HTTPS peer endpoint with a port")
	case cluster.PromoteLearner:
		flags.StringVar(&action.MemberID, "member", "", "Learner's etcd member ID as shown in the membership list")
	case cluster.RemoveMember:
		flags.StringVar(&action.MemberID, "member", "", "etcd member ID as shown in the membership list")
		confirmed = flags.Bool("confirm-remove", false, "Confirm permanent removal of this etcd member")
	default:
		return errors.New("unknown quorum membership command")
	}
	if action.Kind != "list" {
		flags.StringVar(&action.ID, "operation", "", "Persistent operation UUID to reuse if interrupted")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || !compute.ValidID(*clusterID) ||
		(action.Kind != "list" && !compute.ValidID(action.ID)) || (confirmed != nil && !*confirmed) {
		return errors.New("provide a cluster UUID, operation UUID for changes, and --confirm-remove for removal")
	}
	control, closeControl, err := cluster.OpenHostMembership(ctx, *clusterID)
	if err != nil {
		return err
	}
	defer closeControl()
	if action.Kind == "list" {
		snapshot, err := control.Snapshot(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(snapshot)
	}
	receipt, err := control.Change(ctx, action)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(receipt)
}
