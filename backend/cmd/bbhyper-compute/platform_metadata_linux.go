//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"

	"filippo.io/age"
	"virtualization-platform/backup-engine"
	"virtualization-platform/compute-engine"
)

func platformMetadata(ctx context.Context, args []string) error {
	usage := errors.New("usage: bbhyper-compute metadata <capture|verify|stage|schedule> [options]")
	if len(args) == 0 {
		return usage
	}
	switch args[0] {
	case "capture":
		return capturePlatformMetadata(ctx, args[1:])
	case "verify", "stage":
		return examinePlatformMetadata(ctx, args[0], args[1:])
	case "schedule":
		return configureScheduledPlatformMetadata(ctx, args[1:])
	case "run-scheduled":
		if len(args) != 1 {
			return usage
		}
		receipt, err := compute.RunScheduledPlatformMetadata(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(receipt)
	default:
		return usage
	}
}

func capturePlatformMetadata(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata capture", flag.ContinueOnError)
	output := flags.String("output", "", "Absolute path of a new encrypted backup")
	repository := flags.String("repository", "", "Registered local or mounted backup repository UUID")
	generation := flags.String("id", "", "Generation UUID to reuse when resuming a repository backup")
	publicKey := flags.String("recipient", "", "Offline X25519 age recipient")
	if err := flags.Parse(args); err != nil {
		return err
	}
	recipient, err := age.ParseX25519Recipient(*publicKey)
	if err != nil || flags.NArg() != 0 || (*output == "") == (*repository == "") {
		return errors.New("provide a valid age recipient and either a new backup path or a registered repository")
	}
	if *repository != "" {
		if !compute.ValidID(*repository) || !compute.ValidID(*generation) {
			return errors.New("provide a registered repository UUID and a new generation UUID with --id")
		}
		result, err := backup.CaptureRegisteredPlatformMetadata(ctx, *repository, *generation, recipient)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	if *generation != "" {
		return errors.New("--id is only available with --repository")
	}
	result, err := backup.CapturePlatformMetadata(ctx, *output, recipient)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func configureScheduledPlatformMetadata(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata schedule", flag.ContinueOnError)
	repository := flags.String("repository", "", "Registered local or mounted backup repository UUID")
	publicKey := flags.String("recipient", "", "Offline X25519 age recipient")
	if err := flags.Parse(args); err != nil {
		return err
	}
	recipient, err := age.ParseX25519Recipient(*publicKey)
	if err != nil || flags.NArg() != 0 || !compute.ValidID(*repository) {
		return errors.New("provide a registered repository UUID and a valid age recipient")
	}
	if err := compute.ConfigureScheduledPlatformMetadata(ctx, *repository, recipient); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"repository": *repository, "scheduled": true})
}

func examinePlatformMetadata(ctx context.Context, action string, args []string) error {
	flags := flag.NewFlagSet("metadata "+action, flag.ContinueOnError)
	input := flags.String("input", "", "Encrypted BBHyper metadata archive")
	digest := flags.String("sha256", "", "Trusted SHA-256 from the original capture receipt")
	keyFile := flags.String("identity-file", "", "Private age identity file")
	var output *string
	if action == "stage" {
		output = flags.String("output", "", "Absolute path of a new private staging directory")
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *input == "" || *digest == "" || *keyFile == "" || output != nil && *output == "" {
		return errors.New("provide the archive, its trusted SHA-256 and the identity file, plus a new directory when staging")
	}
	keys, err := os.Open(*keyFile)
	if err != nil {
		return err
	}
	defer keys.Close()
	identities, err := age.ParseIdentities(keys)
	if err != nil {
		return errors.New("the private age identity file is invalid")
	}

	var result backup.PlatformMetadataReceipt
	if output == nil {
		result, err = backup.VerifyPlatformMetadata(ctx, *input, *digest, identities...)
	} else {
		result, err = backup.StagePlatformMetadata(ctx, *input, *digest, *output, identities...)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
