package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/update-engine"
)

func runQuorumNodeCommand(ctx context.Context, args []string) error {
	if os.Geteuid() != 0 {
		return errors.New("quorum node provisioning requires root")
	}
	if len(args) == 0 {
		return errors.New("usage: bbhyper-compute quorum-node <configure|provision|import-runtime> [options]")
	}
	switch args[0] {
	case "configure":
		if len(args) != 1 {
			return errors.New("quorum-node configure reads the private node bundle from standard input")
		}
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, cluster.MaxQuorumNodeBundle+1))
		if err != nil || len(raw) > cluster.MaxQuorumNodeBundle {
			return cluster.ErrQuorumNodeConfiguration
		}
		defer clear(raw)
		var bundle cluster.QuorumNodeBundle
		defer func() { clear(bundle.PeerTLS.Key); clear(bundle.ClientTLS.Key) }()
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&bundle); err != nil || decoder.Decode(new(any)) != io.EOF {
			return cluster.ErrQuorumNodeConfiguration
		}
		return compute.ConfigureLocalQuorumNode(ctx, bundle)
	case "provision":
		if len(args) != 1 {
			return errors.New("quorum-node provision reads the private request from standard input")
		}
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, cluster.MaxQuorumProvision+1))
		if err != nil || len(raw) > cluster.MaxQuorumProvision {
			return cluster.ErrQuorumNodeConfiguration
		}
		defer clear(raw)
		var command cluster.QuorumProvisionRequest
		defer command.Bundle.Clear()
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&command); err != nil || decoder.Decode(new(any)) != io.EOF {
			return cluster.ErrQuorumNodeConfiguration
		}
		result, err := compute.ProvisionLocalQuorumNode(ctx, command)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	case "import-runtime":
		flags := flag.NewFlagSet("quorum-node import-runtime", flag.ContinueOnError)
		bundle := flags.String("bundle", "", "Absolute path to the signed etcd-server dependency repository")
		approved := flags.String("manifest", "", "Approved SHA-256 of node-dependencies.json")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || !filepath.IsAbs(*bundle) {
			return errors.New("provide the absolute bundle directory and approved manifest SHA-256")
		}
		runtime, err := update.ReadQuorumRuntime(ctx, *bundle, *approved)
		if err != nil {
			return err
		}
		return cluster.InstallQuorumRuntime(runtime)
	default:
		return errors.New("unknown quorum node command")
	}
}
