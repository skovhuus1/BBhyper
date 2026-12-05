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
	if len(args) != 0 {
		return errors.New("the live migration source fencing request must be read from standard input")
	}
	const maxRequest = 16 << 10
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxRequest+1))
	if err != nil {
		return err
	}
	if len(raw) > maxRequest {
		return errors.New("the live migration source fencing request exceeds its size limit")
	}
	var input compute.LiveMigrationSourceFenceRequest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("expected one live migration source fencing request")
	}
	proof, err := compute.FenceLiveMigrationSource(ctx, input)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(proof)
}
