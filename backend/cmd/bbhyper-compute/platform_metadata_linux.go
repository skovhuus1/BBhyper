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
	"virtualization-platform/compute-engine"
)

func platformMetadata(ctx context.Context, args []string) error {
	usage := errors.New("usage: bbhyper-compute metadata <capture|verify|stage|fetch-mounted|fetch-sftp|fetch-s3|schedule> [options]")
	if len(args) == 0 {
		return usage
	}
	switch args[0] {
	case "capture":
		return capturePlatformMetadata(ctx, args[1:])
	case "verify", "stage":
		return examinePlatformMetadata(ctx, args[0], args[1:])
	case "fetch-mounted", "fetch-sftp", "fetch-s3":
		return fetchPlatformMetadata(ctx, args[0], args[1:])
	case "schedule":
		return configureScheduledPlatformMetadata(ctx, args[1:])
	case "run-scheduled":
		if len(args) != 1 {
			return usage
		}
		receipt, err := compute.RunScheduledPlatformMetadata(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(receipt)
	default:
		return usage
	}
}

func capturePlatformMetadata(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata capture", flag.ContinueOnError)
	output := flags.String("output", "", "Absolute path of a new encrypted backup")
	repository := flags.String("repository", "", "Registered local or mounted backup repository UUID")
	sftp := flags.String("sftp", "", "Registered SFTP backup repository UUID")
	s3 := flags.String("s3", "", "Registered S3 backup repository UUID")
	generation := flags.String("id", "", "Generation UUID to reuse when resuming a repository backup")
	publicKey := flags.String("recipient", "", "Offline X25519 age recipient")
	if err := flags.Parse(args); err != nil {
		return err
	}
	recipient, err := age.ParseX25519Recipient(*publicKey)
	if err != nil || flags.NArg() != 0 {
		return errors.New("provide a valid age recipient")
	}
	if *output == "" {
		return capturePlatformMetadataRepository(ctx, *repository, *sftp, *s3, *generation, recipient)
	}
	if *generation != "" || *repository != "" || *sftp != "" || *s3 != "" {
		return errors.New("--output requires a new file without repository options")
	}
	result, err := backup.CapturePlatformMetadata(ctx, *output, recipient)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func capturePlatformMetadataRepository(ctx context.Context, local, sftp, s3, generation string, recipient *age.X25519Recipient) error {
	repository, transport, err := selectMetadataRepository(local, sftp, s3)
	if err != nil || !compute.ValidID(generation) {
		return errors.New("provide one registered repository and a new generation UUID with --id")
	}
	var result backup.RepositoryMetadataReceipt
	switch transport {
	case compute.PlatformMetadataSFTP:
		result, err = backup.CaptureSFTPPlatformMetadata(ctx, repository, generation, recipient)
	case compute.PlatformMetadataS3:
		result, err = backup.CaptureS3PlatformMetadata(ctx, repository, generation, recipient)
	default:
		result, err = backup.CaptureRegisteredPlatformMetadata(ctx, repository, generation, recipient)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func selectMetadataRepository(local, sftp, s3 string) (string, compute.PlatformMetadataTransport, error) {
	switch {
	case compute.ValidID(local) && sftp == "" && s3 == "":
		return local, compute.PlatformMetadataLocal, nil
	case compute.ValidID(sftp) && local == "" && s3 == "":
		return sftp, compute.PlatformMetadataSFTP, nil
	case compute.ValidID(s3) && local == "" && sftp == "":
		return s3, compute.PlatformMetadataS3, nil
	default:
		return "", "", errors.New("provide exactly one registered backup repository UUID")
	}
}

func fetchPlatformMetadata(ctx context.Context, action string, args []string) error {
	flags := flag.NewFlagSet("metadata "+action, flag.ContinueOnError)
	fetch := backup.FetchMountedPlatformMetadata
	option, description := "repository", "Registered NFS or SMB backup repository UUID"
	switch action {
	case "fetch-sftp":
		fetch = backup.FetchSFTPPlatformMetadata
		option, description = "sftp", "Registered SFTP backup repository UUID"
	case "fetch-s3":
		fetch = backup.FetchS3PlatformMetadata
		option, description = "s3", "Registered S3 backup repository UUID"
	}
	repository := flags.String(option, "", description)
	generation := flags.String("id", "", "Published metadata generation UUID")
	digest := flags.String("sha256", "", "Trusted SHA-256 from the original capture receipt")
	output := flags.String("output", "", "Absolute path of a new local encrypted archive")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !compute.ValidID(*repository) || !compute.ValidID(*generation) || !compute.ValidMediaDigest(*digest) || *output == "" {
		return errors.New("provide a repository UUID, generation UUID, trusted SHA-256 and a new archive path")
	}
	receipt, err := fetch(ctx, *repository, *generation, *digest, *output)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(receipt)
}

func configureScheduledPlatformMetadata(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata schedule", flag.ContinueOnError)
	local := flags.String("repository", "", "Registered local or mounted backup repository UUID")
	sftp := flags.String("sftp", "", "Registered SFTP backup repository UUID")
	s3 := flags.String("s3", "", "Registered S3 backup repository UUID")
	publicKey := flags.String("recipient", "", "Offline X25519 age recipient")
	if err := flags.Parse(args); err != nil {
		return err
	}
	recipient, keyErr := age.ParseX25519Recipient(*publicKey)
	repository, transport, err := selectMetadataRepository(*local, *sftp, *s3)
	if keyErr != nil || err != nil || flags.NArg() != 0 {
		return errors.New("provide one registered repository UUID and a valid age recipient")
	}
	if err := compute.ConfigureScheduledPlatformMetadata(ctx, repository, transport, recipient); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"repository": repository, "transport": transport, "scheduled": true})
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
