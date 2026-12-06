package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"

	"virtualization-platform/cluster-engine"
)

func runMigrationQuorumCommand(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("quorum-node "+args[0], flag.ContinueOnError)
	var scope cluster.LiveMigrationQuorumScope
	flags.StringVar(&scope.ClusterID, "cluster", "", "BBHyper cluster UUID")
	var keyPath, caPath string
	if args[0] == "migration-request" {
		flags.StringVar(&keyPath, "key", "", "New absolute path for the controller private key")
	}
	if args[0] == "migration-sign" {
		flags.StringVar(&caPath, "ca", "", "PEM file containing the quorum client authority chain")
		flags.StringVar(&keyPath, "ca-key", "", "PEM file containing the local quorum client authority key")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if !scope.Valid() || flags.NArg() != 0 {
		return cluster.ErrLiveMigrationAuthority
	}
	switch args[0] {
	case "migration-request":
		if !filepath.IsAbs(keyPath) {
			return errors.New("provide an absolute path for the new controller key")
		}
		csr, key, err := cluster.NewLiveMigrationQuorumRequest(scope)
		if err != nil {
			return err
		}
		defer clear(key)
		file, err := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = file.Write(key)
		if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
			_ = os.Remove(keyPath)
			return err
		}
		_, err = os.Stdout.Write(csr)
		return err
	case "migration-sign":
		csr, err := io.ReadAll(io.LimitReader(os.Stdin, cluster.MaxLiveMigrationCSR+1))
		if err != nil {
			return err
		}
		ca, err := readMigrationQuorumPEM(caPath)
		if err != nil {
			return err
		}
		key, err := readMigrationQuorumPEM(keyPath)
		if err != nil {
			return err
		}
		defer clear(key)
		certificate, err := cluster.SignLiveMigrationQuorumRequest(scope, csr, ca, key)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(certificate)
		return err
	case "migration-grant":
		return cluster.GrantHostLiveMigrationQuorum(ctx, scope)
	default:
		return cluster.ErrLiveMigrationAuthority
	}
}

func readMigrationQuorumPEM(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) == 0 || len(data) > limit {
		clear(data)
		return nil, cluster.ErrLiveMigrationAuthority
	}
	return data, nil
}
