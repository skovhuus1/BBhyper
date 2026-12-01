package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"virtualization-platform/update-engine"
)

func receiveBootstrap(flags *flag.FlagSet, args []string) error {
	id := flags.String("id", "", "Approved release manifest SHA-256")
	channel := flags.String("channel", "stable", "Approved release channel")
	length := flags.Int64("length", 0, "Length of the wire package")
	trust := flags.String("trust-file", "", "Raw Ed25519 public keys provided by management")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if !update.ValidID(*id) || !update.ValidChannel(*channel) || *length <= 0 || *length > update.MaxDeliveryBytes {
		return errors.New("invalid bootstrap manifest, channel or length")
	}
	keys, err := bootstrapTrustFile(*trust)
	if err != nil {
		return err
	}
	cache, err := update.NodeBootstrapCache()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	encoder := json.NewEncoder(os.Stdout)
	result, err := update.CachedBootstrapStatus(ctx, cache, *id, *channel, keys)
	switch {
	case err == nil:
		return encoder.Encode(update.BootstrapResponse{State: "staged", Release: &result})
	case !errors.Is(err, update.ErrDeliveryMissing):
		return err
	}
	if err := encoder.Encode(update.BootstrapResponse{State: "send"}); err != nil {
		return err
	}
	result, err = update.ReceiveBootstrap(ctx, os.Stdin, *length, cache, *id, *channel, keys)
	if err != nil {
		return err
	}
	return encoder.Encode(update.BootstrapResponse{State: "staged", Release: &result})
}

func bootstrapTrustFile(path string) ([]ed25519.PublicKey, error) {
	trusted, err := smallFile(path)
	if err != nil || len(trusted) > ed25519.PublicKeySize*update.MaxBootstrapKeys || len(trusted)%ed25519.PublicKeySize != 0 {
		return nil, errors.New("invalid bootstrap trust file")
	}
	var keys []ed25519.PublicKey
	for offset := 0; offset < len(trusted); offset += ed25519.PublicKeySize {
		keys = append(keys, ed25519.PublicKey(trusted[offset:offset+ed25519.PublicKeySize]))
	}
	return keys, nil
}
