//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"virtualization-platform/backup-engine"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

func recoverPlatformQuorum(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata recover-quorum", flag.ContinueOnError)
	input := flags.String("input", "", "Encrypted BBHyper metadata archive")
	digest := flags.String("sha256", "", "Trusted SHA-256 from the original capture receipt")
	keyFile := flags.String("identity-file", "", "Private age identity file")
	source := flags.String("source-node", "", "Source node UUID in the trusted backup receipt")
	apply := flags.Bool("apply", false, "Hold the archived ownership evidence on a freshly enrolled quorum")
	target := flags.Uint64("target-etcd-cluster", 0, "New independent etcd cluster ID from trusted enrollment")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *input == "" || !compute.ValidMediaDigest(*digest) || *keyFile == "" || !compute.ValidID(*source) {
		return errors.New("provide an archive, its trusted SHA-256, the identity file and the source node UUID")
	}
	if *apply && (os.Geteuid() != 0 || *target == 0) {
		return errors.New("--apply requires root and --target-etcd-cluster from a separate enrolled quorum")
	}
	identities, err := readPlatformIdentity(*keyFile)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp("/var/tmp", ".bbh-quorum-recovery-")
	if err != nil {
		return err
	}
	defer file.Close()
	// Keep the decrypted snapshot available only through the open descriptor.
	if err := os.Remove(file.Name()); err != nil {
		return err
	}
	receipt, config, err := backup.CopyPlatformQuorumEvidence(ctx, *input, *digest, file, identities...)
	if err != nil {
		return err
	}
	if receipt.Node != *source {
		return errors.New("the specified source node differs from the verified quorum backup")
	}
	evidence, err := cluster.ReadArchivedQuorumState(ctx, fmt.Sprintf("/proc/self/fd/%d", file.Fd()), config)
	if err != nil {
		return err
	}
	result := struct {
		State      string                      `json:"state"`
		SourceNode string                      `json:"sourceNode"`
		Archive    cluster.ArchivedQuorumState `json:"archive"`
		Hold       *cluster.QuorumRecoveryHold `json:"hold,omitempty"`
	}{State: "archive-verified", SourceNode: receipt.Node, Archive: evidence}
	if *apply {
		node, err := os.ReadFile("/etc/bbhyper-agent/agent-id")
		if err != nil {
			return err
		}
		hold, err := cluster.HoldHostQuorumRecovery(ctx, strings.TrimSpace(string(node)), receipt.Node, receipt.SHA256, *target, evidence)
		if err != nil {
			return err
		}
		result.State, result.Hold = "ownership-held", &hold
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func attestPlatformQuorumIsolation(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata attest-quorum-isolation", flag.ContinueOnError)
	inventory := flags.String("inventory", "", "Root-owned inventory of former storage writers and their isolation reference")
	operation := flags.String("operation", "", "Persistent UUID for this isolation check")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !filepath.IsAbs(*inventory) || !compute.ValidID(*operation) {
		return errors.New("provide an absolute --inventory path and an --operation UUID")
	}
	result, err := compute.AttestLocalQuorumIsolation(ctx, *inventory, *operation)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
