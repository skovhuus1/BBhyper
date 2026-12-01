package main

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"virtualization-platform/update-engine"
)

func planNode(flags *flag.FlagSet, args []string) error {
	directory := flags.String("directory", ".", "Directory holding the update and signed manifest")
	systemRoot := flags.String("system-root", "/", "Path to the BBHyper system to inspect")
	options := releaseTargetFlags(flags)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	keys, err := readReleaseKeys(options.keyPaths)
	if err != nil {
		return err
	}
	source, err := os.OpenRoot(*directory)
	if err != nil {
		return err
	}
	defer source.Close()
	system, err := os.OpenRoot(*systemRoot)
	if err != nil {
		return err
	}
	defer system.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	plan, err := update.PlanNodeUpdate(ctx, source, system, options.channel, keys)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(plan)
}
