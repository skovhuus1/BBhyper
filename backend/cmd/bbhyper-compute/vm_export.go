package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"

	"virtualization-platform/compute-engine"
)

func exportVM(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("export-vm", flag.ContinueOnError)
	id := flags.String("id", "", "UUID of the stopped VM")
	target := flags.String("destination", "", "Absolute path for the new OVA archive")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !compute.ValidID(*id) || *target == "" {
		return errors.New("provide --id and --destination")
	}
	result, err := compute.ExportLocalVM(ctx, *id, *target)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
