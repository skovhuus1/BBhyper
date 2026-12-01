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
	"strings"
	"syscall"

	"virtualization-platform/update-engine"
)

func stageUpdate(flags *flag.FlagSet, args []string) error {
	directory := flags.String("directory", ".", "Directory holding the offline update and signed manifest")
	cache := flags.String("cache", "/var/lib/bbhyper/update-cache", "Private local update cache")
	channel := flags.String("channel", "stable", "Update channel: stable, beta or development")
	installed := flags.String("installed-version", "", "Target version (defaults to /etc/bbhyper/version)")
	var keyPaths []string
	flags.Func("public-key", "Trusted Ed25519 public key (repeat for key rotation)", func(path string) error {
		if path == "" {
			return errors.New("expected a trusted public key file")
		}
		keyPaths = append(keyPaths, path)
		return nil
	})
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if len(keyPaths) == 0 {
		return errors.New("provide a trusted public key with --public-key")
	}
	if *installed == "" {
		body, err := smallFile("/etc/bbhyper/version")
		if err != nil {
			return fmt.Errorf("read the installed BBHyper version: %w", err)
		}
		value, ok := strings.CutPrefix(strings.TrimSpace(string(body)), "BBHyper ")
		if !ok {
			return errors.New("invalid /etc/bbhyper/version")
		}
		*installed = value
	}
	keys := make([]ed25519.PublicKey, 0, len(keyPaths))
	for _, path := range keyPaths {
		public, err := loadPublicKey(path)
		if err != nil {
			return err
		}
		keys = append(keys, public)
	}
	source, err := os.OpenRoot(*directory)
	if err != nil {
		return err
	}
	defer source.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := update.Stage(ctx, source, *cache, update.Policy{InstalledVersion: *installed, Channel: *channel}, keys)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
