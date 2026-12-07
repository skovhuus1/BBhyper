//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"strings"

	"filippo.io/age"
	"virtualization-platform/backup-engine"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
	"virtualization-platform/host-os"
	"virtualization-platform/update-engine"
)

func platformMetadata(ctx context.Context, args []string) error {
	usage := errors.New("usage: bbhyper-compute metadata <capture|verify|stage|recover-vm|restart-recovered-vm|verify-recovered-vm|recovery-readiness|finalize-quorum-recovery|recover-management|recover-quorum|attest-quorum-isolation|fetch-mounted|fetch-sftp|fetch-s3|fetch-backup-node|schedule> [options]")
	if len(args) == 0 {
		return usage
	}
	switch args[0] {
	case "capture":
		return capturePlatformMetadata(ctx, args[1:])
	case "verify", "stage":
		return examinePlatformMetadata(ctx, args[0], args[1:])
	case "recover-vm":
		return recoverPlatformVM(ctx, args[1:])
	case "restart-recovered-vm":
		return restartRecoveredPlatformVM(ctx, args[1:])
	case "verify-recovered-vm":
		return verifyRecoveredPlatformVM(ctx, args[1:])
	case "recovery-readiness":
		return readPlatformRecoveryReadiness(ctx, args[1:])
	case "finalize-quorum-recovery":
		return finalizePlatformQuorumRecovery(ctx, args[1:])
	case "recover-management":
		return recoverPlatformManagement(ctx, args[1:])
	case "recover-quorum":
		return recoverPlatformQuorum(ctx, args[1:])
	case "attest-quorum-isolation":
		return attestPlatformQuorumIsolation(ctx, args[1:])
	case "fetch-mounted", "fetch-sftp", "fetch-s3", "fetch-backup-node":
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

func finalizePlatformQuorumRecovery(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata finalize-quorum-recovery", flag.ContinueOnError)
	clusterID := flags.String("cluster", "", "Logical cluster UUID undergoing recovery")
	operation := flags.String("operation", "", "Operation UUID retained across retries")
	receipt := flags.String("isolation-receipt", "", "Recent cluster-wide isolation receipt UUID")
	apply := flags.Bool("apply", false, "Return the verified quorum to normal ownership")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !compute.ValidID(*clusterID) || !compute.ValidID(*operation) || !compute.ValidID(*receipt) {
		return errors.New("provide --cluster, --operation and --isolation-receipt with their UUIDs")
	}
	result, err := compute.FinalizeLocalRecovery(ctx, *clusterID, *operation, *receipt, *apply)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func verifyRecoveredPlatformVM(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata verify-recovered-vm", flag.ContinueOnError)
	vm := flags.String("vm", "", "Registered recovered VM UUID")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !compute.ValidID(*vm) {
		return errors.New("provide --vm with the recovered VM UUID")
	}
	receipt, err := compute.VerifyRecoveredVM(ctx, *vm)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(receipt)
}

func readPlatformRecoveryReadiness(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata recovery-readiness", flag.ContinueOnError)
	clusterID := flags.String("cluster", "", "Logical cluster UUID undergoing recovery")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !compute.ValidID(*clusterID) {
		return errors.New("provide --cluster with the logical cluster UUID")
	}
	report, err := compute.ReadLocalRecoveryReadiness(ctx, *clusterID)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}

func restartRecoveredPlatformVM(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata restart-recovered-vm", flag.ContinueOnError)
	vm := flags.String("vm", "", "Registered VM UUID")
	operation := flags.String("operation", "", "Restart operation UUID")
	phase := flags.String("phase", "", "prepare, cancel or resume")
	isolation := flags.String("isolation-receipt", "", "Fresh isolation receipt UUID on the new boot")
	apply := flags.Bool("apply", false, "Commit the restart transition")
	if err := flags.Parse(args); err != nil {
		return err
	}
	action := cluster.RecoveryRestartPhase(*phase)
	if flags.NArg() != 0 || !compute.ValidID(*vm) || !compute.ValidID(*operation) ||
		(action == cluster.RecoveryRestartResume && !compute.ValidID(*isolation)) ||
		(action != cluster.RecoveryRestartResume && *isolation != "") ||
		(action != cluster.RecoveryRestartPrepare && action != cluster.RecoveryRestartCancel && action != cluster.RecoveryRestartResume) {
		return errors.New("provide --vm, --operation and --phase; resume also requires --isolation-receipt")
	}
	result, err := compute.RestartRecoveredVM(ctx, *vm, *operation, *isolation, action, *apply)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func capturePlatformMetadata(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata capture", flag.ContinueOnError)
	output := flags.String("output", "", "Absolute path of a new encrypted backup")
	repository := flags.String("repository", "", "Registered local or mounted backup repository UUID")
	sftp := flags.String("sftp", "", "Registered SFTP backup repository UUID")
	s3 := flags.String("s3", "", "Registered S3 backup repository UUID")
	native := flags.String("backup-node", "", "Registered BBHyper backup node export UUID")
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
		return capturePlatformMetadataRepository(ctx, *repository, *sftp, *s3, *native, *generation, recipient)
	}
	if *generation != "" || *repository != "" || *sftp != "" || *s3 != "" || *native != "" {
		return errors.New("--output requires a new file without repository options")
	}
	result, err := backup.CapturePlatformMetadata(ctx, *output, recipient)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func capturePlatformMetadataRepository(ctx context.Context, local, sftp, s3, native, generation string, recipient *age.X25519Recipient) error {
	repository, transport, err := selectMetadataRepository(local, sftp, s3, native)
	if err != nil || !compute.ValidID(generation) {
		return errors.New("provide one registered repository and a new generation UUID with --id")
	}
	var result backup.RepositoryMetadataReceipt
	switch transport {
	case compute.PlatformMetadataSFTP:
		result, err = backup.CaptureSFTPPlatformMetadata(ctx, repository, generation, recipient)
	case compute.PlatformMetadataS3:
		result, err = backup.CaptureS3PlatformMetadata(ctx, repository, generation, recipient)
	case compute.PlatformMetadataBackupNode:
		result, err = backup.CaptureNativePlatformMetadata(ctx, repository, generation, recipient)
	default:
		result, err = backup.CaptureRegisteredPlatformMetadata(ctx, repository, generation, recipient)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func selectMetadataRepository(local, sftp, s3, native string) (string, compute.PlatformMetadataTransport, error) {
	options := [...]struct {
		id        string
		transport compute.PlatformMetadataTransport
	}{
		{local, compute.PlatformMetadataLocal},
		{sftp, compute.PlatformMetadataSFTP},
		{s3, compute.PlatformMetadataS3},
		{native, compute.PlatformMetadataBackupNode},
	}
	var id string
	var transport compute.PlatformMetadataTransport
	selectionError := errors.New("provide exactly one registered backup repository UUID")
	for _, option := range options {
		if option.id == "" {
			continue
		}
		if id != "" || !compute.ValidID(option.id) {
			return "", "", selectionError
		}
		id, transport = option.id, option.transport
	}
	if id == "" {
		return "", "", selectionError
	}
	return id, transport, nil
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
	case "fetch-backup-node":
		fetch = backup.FetchNativePlatformMetadata
		option, description = "backup-node", "Registered BBHyper backup node export UUID"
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
	native := flags.String("backup-node", "", "Registered BBHyper backup node export UUID")
	publicKey := flags.String("recipient", "", "Offline X25519 age recipient")
	if err := flags.Parse(args); err != nil {
		return err
	}
	recipient, keyErr := age.ParseX25519Recipient(*publicKey)
	repository, transport, err := selectMetadataRepository(*local, *sftp, *s3, *native)
	if keyErr != nil || err != nil || flags.NArg() != 0 {
		return errors.New("provide one registered repository UUID and a valid age recipient")
	}
	if err := compute.ConfigureScheduledPlatformMetadata(ctx, repository, transport, recipient); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"repository": repository, "transport": transport, "scheduled": true})
}

func recoverPlatformVM(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata recover-vm", flag.ContinueOnError)
	input := flags.String("input", "", "Encrypted BBHyper metadata archive")
	digest := flags.String("sha256", "", "Trusted SHA-256 from the original capture receipt")
	keyFile := flags.String("identity-file", "", "Private age identity file")
	vmID := flags.String("vm", "", "VM UUID in the backup")
	source := flags.String("source-node", "", "Source node UUID in the trusted backup receipt")
	handoff := flags.String("handoff", "", "Completed fencing handoff UUID for a clustered VM")
	recovery := flags.String("isolation-receipt", "", "Isolation receipt UUID for restoring a VM after total quorum loss")
	apply := flags.Bool("apply", false, "Register the verified stopped VM on this host")
	sourceStopped := flags.Bool("source-stopped", false, "Confirm the original host is stopped and cannot access the pool")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *input == "" || !compute.ValidMediaDigest(*digest) || *keyFile == "" ||
		!compute.ValidID(*vmID) || !compute.ValidID(*source) || (*handoff != "" && !compute.ValidID(*handoff)) ||
		(*recovery != "" && !compute.ValidID(*recovery)) {
		return errors.New("provide an archive, its trusted SHA-256, the identity file, the VM UUID and the source node UUID")
	}
	if *handoff != "" && *recovery != "" {
		return errors.New("choose either --handoff or --isolation-receipt")
	}
	if *apply && !*sourceStopped {
		return errors.New("--apply requires --source-stopped after taking the original host offline")
	}
	if !hostos.GuestRuntimeAllowed(hostos.InstallationRole()) {
		return errors.New("this host role cannot register VMs")
	}
	identities, err := readPlatformIdentity(*keyFile)
	if err != nil {
		return err
	}
	result, err := compute.RecoverArchivedVM(ctx, *input, *digest, *vmID, *source, *handoff, *recovery, *apply, identities...)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func recoverPlatformManagement(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("metadata recover-management", flag.ContinueOnError)
	input := flags.String("input", "", "Encrypted BBHyper metadata archive")
	digest := flags.String("sha256", "", "Trusted SHA-256 from the original capture receipt")
	keyFile := flags.String("identity-file", "", "Private age identity file")
	source := flags.String("source-node", "", "Source node UUID in the trusted backup receipt")
	apply := flags.Bool("apply", false, "Activate the verified archive on this fresh management installation")
	sourceStopped := flags.Bool("source-stopped", false, "Confirm the original management host is offline")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *input == "" || !compute.ValidMediaDigest(*digest) || *keyFile == "" || !compute.ValidID(*source) {
		return errors.New("provide an archive, its trusted SHA-256, the identity file and the source node UUID")
	}
	if *apply && !*sourceStopped {
		return errors.New("--apply requires --source-stopped after taking the original management host offline")
	}
	identities, err := readPlatformIdentity(*keyFile)
	if err != nil {
		return err
	}
	installedRelease, err := os.ReadFile("/etc/bbhyper/version")
	if err != nil {
		return err
	}
	installed, err := update.ParseInstalledVersion(installedRelease)
	if err != nil {
		return err
	}
	compatible := func(sourceRelease string) bool {
		return update.VersionAtLeast(installed, strings.TrimPrefix(sourceRelease, "BBHyper "))
	}
	result, err := compute.RecoverPlatformManagement(ctx, *input, *digest, *source, *apply, compatible, identities...)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func readPlatformIdentity(path string) ([]age.Identity, error) {
	keys, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer keys.Close()
	identities, err := age.ParseIdentities(keys)
	if err != nil {
		return nil, errors.New("the private age identity file is invalid")
	}
	return identities, nil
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
	identities, err := readPlatformIdentity(*keyFile)
	if err != nil {
		return err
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
