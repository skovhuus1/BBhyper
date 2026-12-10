package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"slices"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func localQCOW2Replication(ctx context.Context, args []string) error {
	if len(args) == 0 || !slices.Contains([]string{"sync", "sync-live", "points", "restore", "send", "receive", "check"}, args[0]) {
		return errors.New("usage: bbhyper-compute local-qcow2-replica <sync|sync-live|points|restore|send|receive|check> --vm UUID --replica UUID --destination-store ID [arguments]")
	}
	action := args[0]
	flags := flag.NewFlagSet("local-qcow2-replica "+action, flag.ContinueOnError)
	vmID := flags.String("vm", "", "Source VM UUID")
	replicaID := flags.String("replica", "", "Stable UUID for this local disk replica")
	store := flags.String("destination-store", "", "Managed local datastore ID")
	var operation, digest, diskID, output, base, baseDigest string
	var checkID, application string
	var timeout uint
	var arguments []string
	if action != "points" {
		flags.StringVar(&operation, "operation", "", "Replica generation UUID, reused when retrying sync")
	}
	if action == "restore" || action == "send" || action == "receive" || action == "check" {
		flags.StringVar(&digest, "manifest-sha256", "", "SHA-256 of the selected generation manifest")
	}
	if action == "restore" {
		flags.StringVar(&diskID, "disk", "", "Data disk UUID, omit for the system disk")
		flags.StringVar(&output, "output", "", "Absolute path to a new .qcow2 image")
	}
	if action == "check" {
		flags.StringVar(&checkID, "check-id", "", "UUID to start or read the same isolated exercise")
		flags.UintVar(&timeout, "timeout", 240, "Seconds to wait for guest boot and application health")
		flags.StringVar(&application, "application", "", "Optional executable inside the recovered guest")
		flags.Func("argument", "Argument for the guest application (repeatable)", func(value string) error {
			arguments = append(arguments, value)
			return nil
		})
	}
	if action == "send" || action == "receive" {
		flags.StringVar(&base, "base-operation", "", "Generation UUID confirmed on both hosts")
		flags.StringVar(&baseDigest, "base-manifest-sha256", "", "SHA-256 of the shared generation manifest")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || *store == "" || !compute.ValidID(*vmID) || !compute.ValidID(*replicaID) {
		return errors.New("provide --vm, --replica and --destination-store")
	}
	if action != "points" && !compute.ValidID(operation) {
		return errors.New("provide --operation")
	}
	if action == "restore" && (len(digest) != 64 || output == "" || (diskID != "" && !compute.ValidID(diskID))) {
		return errors.New("provide --manifest-sha256 and --output, and optionally --disk")
	}
	transfer := backup.ReplicaTransferSpec{VMID: *vmID, PointID: operation, ManifestSHA256: digest,
		BasePointID: base, BaseManifestSHA256: baseDigest}
	if (action == "send" || action == "receive") && !transfer.Valid() {
		return errors.New("provide --manifest-sha256 and, for delta transfer, both --base-operation and --base-manifest-sha256")
	}
	encoder := json.NewEncoder(os.Stdout)
	if action == "check" {
		if timeout == 0 || timeout > 1800 || !compute.ValidID(checkID) {
			return errors.New("provide --check-id and a timeout from 1 to 1800 seconds")
		}
		status, err := compute.DispatchReplicaRestoreCheck(ctx, checkID, backup.ReplicaRestoreCheckRequest{
			VMID: *vmID, ReplicaID: *replicaID, StoreID: *store, PointID: operation, ManifestSHA256: digest,
			RestoreCheckSettings: backup.RestoreCheckSettings{TimeoutSeconds: uint16(timeout), Application: application, Arguments: arguments},
		})
		if err != nil {
			return err
		}
		return encoder.Encode(status)
	}
	if action == "sync" || action == "sync-live" {
		replicate := compute.ReplicateLocalQCOW2
		if action == "sync-live" {
			replicate = compute.ReplicateLiveLocalQCOW2
		}
		result, err := replicate(ctx, *vmID, *replicaID, *store, operation)
		if err != nil {
			return err
		}
		return encoder.Encode(result)
	}
	repository, _, err := backup.OpenLocalDiskReplica(ctx, *store, *vmID, *replicaID, action == "receive")
	if err != nil {
		return err
	}
	defer repository.Close()
	if action == "send" {
		return repository.WriteReplicaPoint(ctx, os.Stdout, transfer)
	}
	if action == "receive" {
		receipt, err := repository.ReceiveReplicaPoint(ctx, os.Stdin, transfer)
		if err != nil {
			return err
		}
		return encoder.Encode(receipt)
	}
	if action == "points" {
		points, err := repository.List()
		if err != nil {
			return err
		}
		return encoder.Encode(points)
	}
	converted, err := compute.RestoreLocalQCOW2ReplicaDisk(ctx, repository, *vmID, operation, digest, diskID, output)
	if err != nil {
		return err
	}
	return encoder.Encode(converted)
}
