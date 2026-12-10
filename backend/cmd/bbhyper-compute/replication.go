package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"

	"virtualization-platform/compute-engine"
	"virtualization-platform/storage-engine"
)

func replicateLocalSystemDisk(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("replicate-local-system-disk", flag.ContinueOnError)
	var request storage.LocalVMReplication
	var base storage.VMReplicationBase
	flags.StringVar(&request.VMID, "vm", "", "Source VM UUID")
	flags.StringVar(&request.ReplicaID, "replica", "", "Stable UUID for this local replica")
	flags.StringVar(&request.OperationID, "operation", "", "UUID to reuse when resuming this replication")
	flags.StringVar(&request.DestinationPoolGUID, "destination-pool", "", "Destination OpenZFS pool GUID")
	flags.StringVar(&base.OperationID, "base-operation", "", "Most recent confirmed replication operation")
	flags.StringVar(&base.VolumeGUID, "base-volume", "", "Confirmed destination volume GUID")
	flags.StringVar(&base.SnapshotGUID, "base-snapshot", "", "Confirmed common snapshot GUID")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !compute.ValidID(request.VMID) || !compute.ValidID(request.ReplicaID) ||
		!compute.ValidID(request.OperationID) || !storage.ValidZFSGUID(request.DestinationPoolGUID) {
		return errors.New("provide --vm, --replica, --operation and --destination-pool")
	}
	if base != (storage.VMReplicationBase{}) {
		if !compute.ValidID(base.OperationID) || !storage.ValidZFSGUID(base.VolumeGUID) || !storage.ValidZFSGUID(base.SnapshotGUID) {
			return errors.New("an incremental replication requires --base-operation, --base-volume and --base-snapshot")
		}
		request.Base = &base
	}
	return compute.WithLocalReplicaLock(ctx, request.ReplicaID, func() error {
		return runLocalSystemDiskReplication(ctx, request)
	})
}

func runLocalSystemDiskReplication(ctx context.Context, request storage.LocalVMReplication) error {
	checkpoint, err := compute.PrepareLocalSystemDiskReplication(ctx, &request, "")
	if err != nil {
		return err
	}
	point, err := storage.TransferLocalVMReplication(ctx, request, checkpoint)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(point)
}
