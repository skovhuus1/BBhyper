package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"virtualization-platform/update-engine"
)

func nodeUpdate(flags *flag.FlagSet, args []string, prepare bool) error {
	directory := flags.String("directory", ".", "Directory holding the update and signed manifest")
	systemRoot := flags.String("system-root", "/", "Path to the BBHyper system to inspect")
	options := releaseTargetFlags(flags)
	var expected, transactions string
	if prepare {
		flags.StringVar(&expected, "expect-plan", "", "Approved planId returned by plan-node")
		flags.StringVar(&transactions, "transaction-dir", "/var/lib/bbhyper/update-transactions", "Private local directory for prepared updates")
	}
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if prepare && (transactions == "" || !update.ValidID(expected)) {
		return errors.New("provide an approved --expect-plan and a private --transaction-dir")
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
	if prepare {
		result, err := update.PrepareNodeUpdate(ctx, source, system, transactions, options.channel, expected, keys)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	plan, err := update.PlanNodeUpdate(ctx, source, system, options.channel, keys)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(plan)
}
