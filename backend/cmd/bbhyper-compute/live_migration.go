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
	if len(args) != 0 {
		return compute.LiveMigrationVMRequest{}, errors.New("the live migration request must be read from standard input")
	}
	const maxRequest = 16 << 10
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxRequest+1))
	if err != nil {
		return compute.LiveMigrationVMRequest{}, err
	}
	if len(raw) > maxRequest {
		return compute.LiveMigrationVMRequest{}, errors.New("the live migration request exceeds its size limit")
	}
	var input compute.LiveMigrationVMRequest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return compute.LiveMigrationVMRequest{}, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return compute.LiveMigrationVMRequest{}, errors.New("expected one live migration request")
	}
	return input, nil
}
