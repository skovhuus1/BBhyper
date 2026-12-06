package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"

	"virtualization-platform/compute-engine"
)

func runLiveMigrationSourceInspection(ctx context.Context, args []string) error {
	var input compute.LiveMigrationPreparation
	if err := readLiveMigrationCommand(args, &input, 16<<10); err != nil {
		return err
	}
	source, err := compute.InspectLiveMigrationSource(ctx, input)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(source)
}

func runLiveMigrationDestinationInspection(ctx context.Context, args []string) error {
	var target compute.LiveMigrationTarget
	if err := readLiveMigrationCommand(args, &target, 1<<20); err != nil {
		return err
	}
	return compute.InspectLiveMigrationDestination(ctx, target)
}

func runLiveMigrationDiskDestinationInspection(ctx context.Context, args []string) error {
	var target compute.LiveMigrationDiskTarget
	if err := readLiveMigrationCommand(args, &target, 1<<20); err != nil {
		return err
	}
	return compute.InspectLiveMigrationDiskDestination(ctx, target)
}

func runLiveMigrationSourcePreparation(ctx context.Context, args []string) error {
	var input compute.LiveMigrationPreparation
	if err := readLiveMigrationCommand(args, &input, 16<<10); err != nil {
		return err
	}
	source, err := compute.PrepareLiveMigrationSource(ctx, input)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(source)
}

func runLiveMigrationDiskReservation(ctx context.Context, args []string) error {
	var target compute.LiveMigrationDiskTarget
	if err := readLiveMigrationCommand(args, &target, 1<<20); err != nil {
		return err
	}
	receipt, err := compute.ReserveLiveMigrationDestinationDisk(ctx, target)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(receipt)
}

func runLiveMigrationDiskOffer(ctx context.Context, args []string) error {
	var input compute.LiveMigrationPeerPlan
	if err := readLiveMigrationCommand(args, &input, 32<<10); err != nil {
		return err
	}
	offer, err := compute.OfferLiveMigrationDisk(ctx, input)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(offer)
}

func runLiveMigrationDiskConnection(ctx context.Context, args []string) error {
	var input compute.LiveMigrationDiskConnection
	if err := readLiveMigrationCommand(args, &input, 32<<10); err != nil {
		return err
	}
	progress, err := compute.ConnectLiveMigrationDisk(ctx, input)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(progress)
}

func runLiveMigrationDiskFinalization(ctx context.Context, args []string) error {
	var input compute.LiveMigrationPeerPlan
	if err := readLiveMigrationCommand(args, &input, 32<<10); err != nil {
		return err
	}
	proof, err := compute.FinalizeLiveMigrationDisk(ctx, input)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(proof)
}

func runLiveMigrationPreparation(ctx context.Context, args []string) error {
	var target compute.LiveMigrationTarget
	if err := readLiveMigrationCommand(args, &target, 1<<20); err != nil {
		return err
	}
	prepared, err := compute.PrepareLiveMigrationDestination(ctx, target)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(prepared)
}

func runLiveMigrationDiscard(ctx context.Context, args []string) error {
	var input compute.LiveMigrationPreparation
	if err := readLiveMigrationCommand(args, &input, 16<<10); err != nil {
		return err
	}
	return compute.DiscardLiveMigrationDestination(ctx, input)
}

func runLiveMigrationCancelSource(ctx context.Context, args []string) error {
	input, err := readLiveMigrationVMRequest(args)
	if err != nil {
		return err
	}
	return compute.CancelLiveMigrationSource(ctx, input)
}

func runLiveMigrationSourceReadiness(ctx context.Context, args []string) error {
	input, err := readLiveMigrationVMRequest(args)
	if err != nil {
		return err
	}
	return compute.CheckLiveMigrationSourceReady(ctx, input)
}

func runLiveMigrationContinueSource(ctx context.Context, args []string) error {
	input, err := readLiveMigrationVMRequest(args)
	if err != nil {
		return err
	}
	return compute.ContinueLiveMigrationSource(ctx, input)
}

func runLiveMigrationFenceSource(ctx context.Context, args []string) error {
	input, err := readLiveMigrationVMRequest(args)
	if err != nil {
		return err
	}
	proof, err := compute.FenceLiveMigrationSource(ctx, input)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(proof)
}

func runLiveMigrationFenceDiskSource(ctx context.Context, args []string) error {
	var input compute.LiveMigrationDiskFence
	if err := readLiveMigrationCommand(args, &input, 32<<10); err != nil {
		return err
	}
	proof, err := compute.FenceLiveMigrationSourceWithDisk(ctx, input)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(proof)
}

func runLiveMigrationActivation(ctx context.Context, args []string) error {
	input, err := readLiveMigrationVMRequest(args)
	if err != nil {
		return err
	}
	receipt, err := compute.ActivateLiveMigrationDestination(ctx, input)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(receipt)
}

func readLiveMigrationVMRequest(args []string) (compute.LiveMigrationVMRequest, error) {
	var input compute.LiveMigrationVMRequest
	err := readLiveMigrationCommand(args, &input, 16<<10)
	return input, err
}

func readLiveMigrationCommand(args []string, input any, maxRequest int64) error {
	if len(args) != 0 {
		return errors.New("the live migration request must be read from standard input")
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxRequest+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > maxRequest {
		return errors.New("the live migration request exceeds its size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("expected one live migration request")
	}
	return nil
}
