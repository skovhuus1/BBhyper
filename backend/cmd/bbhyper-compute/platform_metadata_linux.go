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
)

func platformMetadata(ctx context.Context, args []string) error {
	usage := errors.New("usage: bbhyper-compute metadata <capture|verify|stage> [options]")
	if len(args) == 0 {
		return usage
	}
	switch args[0] {
	case "capture":
		return capturePlatformMetadata(ctx, args[1:])
	case "verify", "stage":
		return examinePlatformMetadata(ctx, args[0], args[1:])
	default:
		return usage
	}
}

func capturePlatformMetadata(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata capture", flag.ContinueOnError)
	output := flags.String("output", "", "Absolute path of a new encrypted backup")
	publicKey := flags.String("recipient", "", "Offline X25519 age recipient")
	if err := flags.Parse(args); err != nil {
		return err
	}
	recipient, err := age.ParseX25519Recipient(*publicKey)
	if err != nil || flags.NArg() != 0 || *output == "" {
		return errors.New("provide a valid age recipient and a new backup path")
	}
	result, err := backup.CapturePlatformMetadata(ctx, *output, recipient)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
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
