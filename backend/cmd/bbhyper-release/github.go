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
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"virtualization-platform/update-engine"
)

func gitHubSourceFlags(flags *flag.FlagSet) (*string, *string) {
	repository := flags.String("repository", "skovhuus1/BBhyper", "GitHub Releases repository in owner/name form")
	token := flags.String("token-file", "", "File containing a scoped, read-only GitHub token")
	return repository, token
}

func gitHubUpdate(flags *flag.FlagSet, args []string, fetch bool) error {
	repository, tokenFile := gitHubSourceFlags(flags)
	options := releasePolicyFlags(flags)
	var cache, expected string
	timeout := 2 * time.Minute
	if fetch {
		flags.StringVar(&cache, "cache", updateCache, "Private local update cache")
		flags.StringVar(&expected, "expect", "", "Manifest ID returned by a previous check")
		timeout = 15 * time.Minute
	}
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	policy, keys, err := options.load()
	if err != nil {
		return err
	}
	client, err := loadGitHub(*repository, *tokenFile)
	if err != nil {
		return err
	}
	interrupt, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(interrupt, timeout)
	defer cancel()
	encoder := json.NewEncoder(os.Stdout)
	if fetch {
		result, err := client.Fetch(ctx, cache, policy, keys, expected)
		if err != nil {
			return err
		}
		return encoder.Encode(result)
	}
	result, err := client.Check(ctx, policy, keys)
	if err != nil {
		return err
	}
	return encoder.Encode(result)
}

func fetchISO(flags *flag.FlagSet, args []string) error {
	repository, tokenFile := gitHubSourceFlags(flags)
	tag := flags.String("tag", "", "Published BBHyper release tag")
	output := flags.String("output", "", "Destination directory for the verified ISO")
	key := flags.String("public-key", "", "Trusted Ed25519 public key")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *tag == "" || *output == "" || *key == "" {
		return errors.New("provide --tag, --output and --public-key")
	}
	public, err := loadPublicKey(*key)
	if err != nil {
		return err
	}
	client, err := loadGitHub(*repository, *tokenFile)
	if err != nil {
		return err
	}
	interrupt, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(interrupt, 12*time.Hour)
	defer cancel()
	release, err := client.FetchISO(ctx, *tag, *output, []ed25519.PublicKey{public})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, "Verified", filepath.Join(*output, update.Image), "for BBHyper", release.Version)
	return err
}

func loadGitHub(repository, tokenFile string) (*update.GitHub, error) {
	token := ""
	if tokenFile != "" {
		data, err := smallFile(tokenFile)
		if err != nil {
			return nil, errors.New("could not read the GitHub token file")
		}
		token = strings.TrimSpace(string(data))
		clear(data)
		if token == "" {
			return nil, errors.New("the GitHub token file is empty")
		}
	}
	return update.NewGitHub(repository, token)
}
