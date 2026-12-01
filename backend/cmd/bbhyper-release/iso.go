package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"virtualization-platform/update-engine"
)

func imageCommand(flags *flag.FlagSet, args []string, split bool) error {
	directory := flags.String("directory", ".", "Directory holding the ISO or its parts")
	output := flags.String("output", "", "Destination directory")
	manifest := flags.String("manifest", "", "Manifest path (defaults to the source directory)")
	signature := flags.String("signature", "", "Signature path (defaults to the source directory)")
	key := flags.String("public-key", "", "Trusted Ed25519 public key")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *output == "" || *key == "" {
		return errors.New("provide --output and --public-key")
	}
	if *manifest == "" {
		*manifest = filepath.Join(*directory, update.ManifestFile)
	}
	if *signature == "" {
		*signature = filepath.Join(*directory, update.SignatureFile)
	}
	payload, err := smallFile(*manifest)
	if err != nil {
		return err
	}
	encodedSignature, err := smallFile(*signature)
	if err != nil {
		return err
	}
	sig, err := update.DecodeSignature(encodedSignature)
	if err != nil {
		return err
	}
	public, err := loadPublicKey(*key)
	if err != nil {
		return err
	}
	release, err := update.VerifyManifest(payload, sig, public)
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
	if split {
		if err := release.SplitISO(ctx, source, *output); err != nil {
			return err
		}
		_, err = fmt.Fprintln(os.Stdout, "Verified ISO parts in", *output)
		return err
	}
	if err := release.AssembleISO(ctx, source, *output); err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, "Verified", filepath.Join(*output, update.Image))
	return err
}
