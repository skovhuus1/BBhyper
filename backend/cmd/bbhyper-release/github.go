package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"virtualization-platform/update-engine"
)

func gitHubUpdate(flags *flag.FlagSet, args []string, fetch bool) error {
	repository := flags.String("repository", "skovhuus1/BBhyper", "GitHub Releases repository in owner/name form")
	tokenFile := flags.String("token-file", "", "File containing a scoped, read-only GitHub token")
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
	token := ""
	if *tokenFile != "" {
		data, err := smallFile(*tokenFile)
		if err != nil {
			return errors.New("could not read the GitHub token file")
		}
		token = strings.TrimSpace(string(data))
		clear(data)
		if token == "" {
			return errors.New("the GitHub token file is empty")
		}
	}
	client, err := update.NewGitHub(*repository, token)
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
