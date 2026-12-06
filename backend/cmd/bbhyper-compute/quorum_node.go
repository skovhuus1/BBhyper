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
	if len(args) == 0 {
		return errors.New("usage: bbhyper-compute quorum-node <configure|provision|request-certificates|sign-certificates|import-runtime|migration-request|migration-sign|migration-grant> [options]")
	}
	switch args[0] {
	case "migration-request", "migration-sign", "migration-grant":
		return runMigrationQuorumCommand(ctx, args)
	}
	if args[0] == "sign-certificates" {
		return signQuorumCertificateRequests(args[1:])
	}
	if os.Geteuid() != 0 {
		return errors.New("quorum node provisioning requires root")
	}
	switch args[0] {
	case "request-certificates":
		if len(args) != 1 {
			return errors.New("quorum-node request-certificates reads its request from standard input")
		}
		var request cluster.QuorumKeyRequest
		if err := decodeQuorumCommand(os.Stdin, &request, cluster.MaxQuorumCSR); err != nil {
			return err
		}
		requests, err := compute.GenerateLocalQuorumRequests(ctx, request)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(requests)
	case "configure":
		if len(args) != 1 {
			return errors.New("quorum-node configure reads the private node bundle from standard input")
		}
		var bundle cluster.QuorumNodeBundle
		defer func() { clear(bundle.PeerTLS.Key); clear(bundle.ClientTLS.Key) }()
		if err := decodeQuorumCommand(os.Stdin, &bundle, cluster.MaxQuorumNodeBundle); err != nil {
			return err
		}
		return compute.ConfigureLocalQuorumNode(ctx, bundle)
	case "provision":
		if len(args) != 1 {
			return errors.New("quorum-node provision reads the private request from standard input")
		}
		var command cluster.QuorumProvisionRequest
		defer command.Bundle.Clear()
		if err := decodeQuorumCommand(os.Stdin, &command, cluster.MaxQuorumProvision); err != nil {
			return err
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

func decodeQuorumCommand(reader io.Reader, target any, limit int64) error {
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	defer clear(raw)
	if err != nil || int64(len(raw)) > limit {
		return cluster.ErrQuorumNodeConfiguration
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil || decoder.Decode(new(any)) != io.EOF {
		return cluster.ErrQuorumNodeConfiguration
	}
	return nil
}

func signQuorumCertificateRequests(args []string) error {
	flags := flag.NewFlagSet("quorum-node sign-certificates", flag.ContinueOnError)
	peerCA := flags.String("peer-ca", "", "PEM file containing the quorum peer authority chain")
	peerKey := flags.String("peer-key", "", "PEM file containing the local quorum peer authority key")
	clientCA := flags.String("client-ca", "", "PEM file containing the quorum client authority chain")
	clientKey := flags.String("client-key", "", "PEM file containing the local quorum client authority key")
	bind := flags.String("bind", "", "Local IP address on which the destination listens")
	etcdCluster := flags.Uint64("etcd-cluster", 0, "Pinned etcd cluster ID in decimal or 0x-prefixed hexadecimal")
	var endpoints []string
	flags.Func("endpoint", "HTTPS URL of an existing quorum member, repeat for additional members", func(value string) error {
		endpoints = append(endpoints, value)
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *bind == "" || *etcdCluster == 0 || len(endpoints) == 0 {
		return errors.New("provide the quorum bind address, existing endpoints, pinned etcd cluster ID and authority files")
	}
	var requests cluster.QuorumCertificateRequests
	if err := decodeQuorumCommand(os.Stdin, &requests, cluster.MaxQuorumCSR); err != nil {
		return err
	}
	var material [4][]byte
	for i, path := range [...]string{*peerCA, *peerKey, *clientCA, *clientKey} {
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		material[i], err = io.ReadAll(io.LimitReader(file, 64<<10+1))
		defer clear(material[i])
		if err := errors.Join(err, file.Close()); err != nil {
			return err
		}
		if len(material[i]) == 0 || len(material[i]) > 64<<10 {
			return cluster.ErrQuorumNodeConfiguration
		}
	}
	bundle, err := cluster.SignQuorumRequests(requests, material[0], material[1], material[2], material[3],
		*bind, *etcdCluster, endpoints)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(bundle)
}
