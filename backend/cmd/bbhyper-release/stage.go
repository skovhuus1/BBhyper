package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"virtualization-platform/update-engine"
)

const updateCache = "/var/lib/bbhyper/update-cache"

type policyOptions struct {
	channel   string
	installed string
	keyPaths  []string
}

func releasePolicyFlags(flags *flag.FlagSet) *policyOptions {
	options := releaseTargetFlags(flags)
	flags.StringVar(&options.installed, "installed-version", "", "Target version (defaults to /etc/bbhyper/version)")
	return options
}

func releaseTargetFlags(flags *flag.FlagSet) *policyOptions {
	options := new(policyOptions)
	flags.StringVar(&options.channel, "channel", "stable", "Update channel: stable, beta or development")
	bindReleaseKeys(flags, &options.keyPaths)
	return options
}

func bindReleaseKeys(flags *flag.FlagSet, paths *[]string) {
	flags.Func("public-key", "Trusted Ed25519 public key (repeat for key rotation)", func(path string) error {
		if path == "" {
			return errors.New("expected a trusted public key file")
		}
		*paths = append(*paths, path)
		return nil
	})
}

func (options *policyOptions) load() (update.Policy, []ed25519.PublicKey, error) {
	keys, err := readReleaseKeys(options.keyPaths)
	if err != nil {
		return update.Policy{}, nil, err
	}
	installed := options.installed
	if installed == "" {
		body, err := smallFile("/etc/bbhyper/version")
		if err != nil {
			return update.Policy{}, nil, fmt.Errorf("read the installed BBHyper version: %w", err)
		}
		installed, err = update.ParseInstalledVersion(body)
		if err != nil {
			return update.Policy{}, nil, err
		}
	}
	return update.Policy{InstalledVersion: installed, Channel: options.channel}, keys, nil
}

func readReleaseKeys(paths []string) ([]ed25519.PublicKey, error) {
	if len(paths) == 0 {
		return nil, errors.New("provide a trusted public key with --public-key")
	}
	keys := make([]ed25519.PublicKey, 0, len(paths))
	for _, path := range paths {
		public, err := loadPublicKey(path)
		if err != nil {
			return nil, err
		}
		keys = append(keys, public)
	}
	return keys, nil
}

func stageUpdate(flags *flag.FlagSet, args []string) error {
	directory := flags.String("directory", ".", "Directory holding the offline update and signed manifest")
	cache := flags.String("cache", updateCache, "Private local update cache")
	options := releasePolicyFlags(flags)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	policy, keys, err := options.load()
	if err != nil {
		return err
	}
	source, err := os.OpenRoot(*directory)
	if err != nil {
		return err
	}
	defer source.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := update.Stage(ctx, source, *cache, policy, keys)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
