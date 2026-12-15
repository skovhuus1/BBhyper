package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"virtualization-platform/network-engine"
)

func manageFirewall(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "remove" {
		return network.RemoveFirewall(ctx)
	}
	usage := errors.New("usage: network firewall preview|check|apply < policy.json, or network firewall remove")
	if len(args) != 1 || args[0] != "preview" && args[0] != "check" && args[0] != "apply" {
		return usage
	}
	const max = 1 << 20
	data, err := io.ReadAll(io.LimitReader(os.Stdin, max+1))
	if err != nil {
		return err
	}
	if len(data) > max || !json.Valid(data) {
		return usage
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var policy network.Firewall
	if err := decoder.Decode(&policy); err != nil {
		return err
	}
	if args[0] == "preview" {
		script, err := policy.Script()
		if err != nil {
			return err
		}
		_, err = fmt.Print(script)
		return err
	}
	return policy.Apply(ctx, args[0] == "check")
}
