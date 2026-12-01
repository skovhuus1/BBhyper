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

func offlineNodeUpdate(flags *flag.FlagSet, args []string, recoverFiles bool) error {
	systemRoot := flags.String("system-root", "", "Mounted root of the offline BBHyper node")
	planID := flags.String("expect-plan", "", "Approved planId returned by plan-node")
	transactions := flags.String("transaction-dir", "/var/lib/bbhyper/update-transactions", "Private local directory for prepared updates")
	options := releaseTargetFlags(flags)
	var replaceConfig bool
	if !recoverFiles {
		flags.BoolVar(&replaceConfig, "replace-config", false, "Allow every reviewed configuration change in the approved plan")
	}
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *systemRoot == "" || *transactions == "" || !update.ValidID(*planID) {
		return errors.New("provide --system-root, --expect-plan and a private --transaction-dir")
	}
	keys, err := readReleaseKeys(options.keyPaths)
	if err != nil {
		return err
	}
	system, err := os.OpenRoot(*systemRoot)
	if err != nil {
		return err
	}
	defer system.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := update.UpdateOfflineNode(ctx, system, *transactions, *planID, options.channel, keys, replaceConfig, recoverFiles)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
