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

func installBootstrap(flags *flag.FlagSet, args []string) error {
	root := flags.String("system-root", "/", "Root of the fresh Debian node")
	id := flags.String("expect-manifest", "", "Approved release manifest SHA-256")
	options := releaseTargetFlags(flags)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *root == "" || !update.ValidID(*id) || !update.ValidChannel(options.channel) {
		return errors.New("provide the approved --expect-manifest and release channel")
	}
	keys, err := readReleaseKeys(options.keyPaths)
	if err != nil {
		return err
	}
	system, err := os.OpenRoot(*root)
	if err != nil {
		return err
	}
	defer system.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := update.InstallBootstrapApplication(ctx, system, *id, options.channel, keys)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func installDependencies(flags *flag.FlagSet, args []string) error {
	directory := flags.String("directory", ".", "Signed local Debian dependency repository")
	expected := flags.String("expect-manifest", "", "Approved dependency manifest SHA-256")
	simulate := flags.Bool("simulate", false, "Verify the bundle and check the package transaction without applying it")
	var keyPaths []string
	bindReleaseKeys(flags, &keyPaths)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if !update.ValidID(*expected) {
		return errors.New("provide the approved Debian dependency --expect-manifest")
	}
	keys, err := readReleaseKeys(keyPaths)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(*directory)
	if err != nil {
		return err
	}
	defer root.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	receipt, err := update.InstallDebianDependencies(ctx, root, *expected, keys, *simulate, os.Stderr)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(receipt)
}
