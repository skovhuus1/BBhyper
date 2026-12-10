package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"

	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func replicaNetworkExercise(ctx context.Context, args []string) error {
	if len(args) != 1 || !compute.ValidID(args[0]) {
		return errors.New("provide an exercise UUID and the exercise JSON on stdin")
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, backup.ReplicaNetworkExerciseRecordLimit))
	if err != nil {
		return err
	}
	if len(data) >= backup.ReplicaNetworkExerciseRecordLimit {
		return errors.New("replica exercise input exceeds the host job size limit")
	}
	var input backup.ReplicaNetworkExerciseRequest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("provide exactly one exercise on stdin")
	}
	status, err := compute.DispatchReplicaNetworkExercise(ctx, args[0], input)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(status)
}
