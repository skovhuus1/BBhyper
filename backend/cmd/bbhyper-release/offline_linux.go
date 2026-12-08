package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"virtualization-platform/update-engine"
)

func offlineNodeUpdate(flags *flag.FlagSet, args []string, recoverFiles bool) error {
	systemRoot := flags.String("system-root", "", "Mounted root of the offline BBHyper node")
	planID := flags.String("expect-plan", "", "Approved planId returned by plan-node")
	transactions := flags.String("transaction-dir", "/var/lib/bbhyper/update-transactions", "Private local directory for prepared updates")
	options := releaseTargetFlags(flags)
	var replaceConfig bool
	if !recoverFiles {
		flags.BoolVar(&replaceConfig, "replace-config", false, "Allow every reviewed configuration change in the approved plan")
	}
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *systemRoot == "" || *transactions == "" || !update.ValidID(*planID) {
		return errors.New("provide --system-root, --expect-plan and a private --transaction-dir")
	}
	keys, err := readReleaseKeys(options.keyPaths)
	if err != nil {
		return err
	}
	system, err := os.OpenRoot(*systemRoot)
	if err != nil {
		return err
	}
	defer system.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := update.UpdateOfflineNode(ctx, system, *transactions, *planID, options.channel, keys, replaceConfig, recoverFiles)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func bootNodeUpdateCommand(flags *flag.FlagSet, args []string) error {
	var planID, channel, operation string
	var replaceConfig bool
	if flags.Name() == "schedule-node" || flags.Name() == "cancel-scheduled-node" {
		flags.StringVar(&planID, "expect-plan", "", "Approved planId returned by plan-node")
	}
	if flags.Name() == "schedule-node" {
		flags.StringVar(&channel, "channel", "stable", "Release channel of the prepared transaction")
		flags.BoolVar(&replaceConfig, "replace-config", false, "Allow every reviewed configuration change in the approved plan")
	}
	if flags.Name() == "run-boot-reboot" {
		flags.StringVar(&operation, "operation", "", "Approved restart operation ID")
	}
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var result any
	var err error
	switch flags.Name() {
	case "schedule-node":
		result, err = update.ScheduleBootNodeUpdate(ctx, planID, channel, replaceConfig)
	case "scheduled-node":
		result, err = update.BootNodeUpdateStatus()
	case "cancel-scheduled-node":
		result, err = update.CancelBootNodeUpdate(planID)
	case "apply-system-update":
		return update.ApplyBootNodeUpdate(ctx)
	case "refresh-host-boot-menu":
		return update.RefreshHostBootMenu(ctx)
	case "clean-node-updates":
		return update.CleanupNodeUpdates(ctx)
	case "run-boot-reboot":
		return update.RunApprovedBootNodeReboot(ctx, operation)
	case "control-boot-update":
		var input update.BootNodeCommand
		decoder := json.NewDecoder(io.LimitReader(os.Stdin, 4096))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || !input.Valid() {
			return errors.New("invalid boot update command")
		}
		receipt, operationErr := update.ControlBootNodeUpdate(ctx, input)
		response := update.BootNodeResponse{Update: &receipt}
		if operationErr != nil {
			fmt.Fprintln(os.Stderr, operationErr)
			response.Update = nil
			switch {
			case errors.Is(operationErr, update.ErrBootUpdateChanged):
				response.Code = "update_boot_changed"
			case errors.Is(operationErr, update.ErrBootGuestsActive):
				response.Code = "update_boot_workloads_active"
			case errors.Is(operationErr, update.ErrBootBackupActive):
				response.Code = "update_boot_backup_active"
			case errors.Is(operationErr, syscall.EWOULDBLOCK):
				response.Code = "host_busy"
			case errors.Is(operationErr, context.Canceled), errors.Is(operationErr, context.DeadlineExceeded):
				response.Code = "update_boot_interrupted"
			default:
				response.Code = "update_boot_rejected"
			}
		}
		result = response
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func hostRestartCommand(flags *flag.FlagSet, args []string) error {
	var operation string
	if flags.Name() == "run-host-restart" {
		flags.StringVar(&operation, "operation", "", "Approved host restart operation ID")
	}
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if flags.Name() == "run-host-restart" {
		return update.RunApprovedHostRestart(ctx, operation)
	}
	var input update.HostRestartCommand
	decoder := json.NewDecoder(io.LimitReader(os.Stdin, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || !input.Valid() {
		return errors.New("invalid host restart command")
	}
	receipt, err := update.ControlHostRestart(ctx, input)
	response := update.HostRestartResponse{Receipt: &receipt}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		response.Receipt = nil
		switch {
		case errors.Is(err, update.ErrHostRestartChanged):
			response.Code = "host_restart_changed"
		case errors.Is(err, update.ErrHostRestartPending):
			response.Code = "host_restart_pending"
		case errors.Is(err, update.ErrHostRestartUpdate):
			response.Code = "host_restart_update_pending"
		case errors.Is(err, update.ErrBootGuestsActive):
			response.Code = "host_restart_workloads_active"
		case errors.Is(err, update.ErrBootBackupActive):
			response.Code = "host_restart_backup_active"
		case errors.Is(err, syscall.EWOULDBLOCK):
			response.Code = "host_busy"
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			response.Code = "host_restart_unconfirmed"
		default:
			response.Code = "host_restart_failed"
		}
	}
	return json.NewEncoder(os.Stdout).Encode(response)
}

func installBootstrap(flags *flag.FlagSet, args []string) error {
	root := flags.String("system-root", "/", "Root of the fresh Debian node")
	id := flags.String("expect-manifest", "", "Approved release manifest SHA-256")
	options := releaseTargetFlags(flags)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *root == "" || !update.ValidID(*id) || !update.ValidChannel(options.channel) {
		return errors.New("provide the approved --expect-manifest and release channel")
	}
	keys, err := readReleaseKeys(options.keyPaths)
	if err != nil {
		return err
	}
	system, err := os.OpenRoot(*root)
	if err != nil {
		return err
	}
	defer system.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := update.InstallBootstrapApplication(ctx, system, *id, options.channel, keys)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func installDependencies(flags *flag.FlagSet, args []string) error {
	directory := flags.String("directory", ".", "Signed local Debian dependency repository")
	expected := flags.String("expect-manifest", "", "Approved dependency manifest SHA-256")
	simulate := flags.Bool("simulate", false, "Verify the bundle and check the package transaction without applying it")
	var keyPaths []string
	bindReleaseKeys(flags, &keyPaths)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if !update.ValidID(*expected) {
		return errors.New("provide the approved Debian dependency --expect-manifest")
	}
	keys, err := readReleaseKeys(keyPaths)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(*directory)
	if err != nil {
		return err
	}
	defer root.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	receipt, err := update.InstallDebianDependencies(ctx, root, *expected, keys, *simulate, os.Stderr)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(receipt)
}

func receiveDependencies(flags *flag.FlagSet, args []string) error {
	expected := flags.String("expect-manifest", "", "Approved dependency manifest SHA-256")
	trust := flags.String("trust-file", "", "Raw Ed25519 public keys provided by management")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if !update.ValidID(*expected) {
		return update.ErrDeliveryRejected
	}
	keys, err := bootstrapTrustFile(*trust)
	if err != nil {
		return err
	}
	directory, err := update.NodeBootstrapCache()
	if err != nil {
		return err
	}
	cache, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer cache.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	encoder := json.NewEncoder(os.Stdout)
	root, err := update.OpenCachedDependencies(cache, *expected)
	reused := err == nil
	if errors.Is(err, os.ErrNotExist) {
		if err := encoder.Encode(update.DependencyBootstrapResponse{State: "send"}); err != nil {
			return err
		}
		root, err = update.ReceiveDependencies(ctx, os.Stdin, cache, *expected, keys)
	}
	if err != nil {
		return err
	}
	defer root.Close()
	receipt, err := update.InstallDebianDependencies(ctx, root, *expected, keys, false, os.Stderr)
	if err != nil {
		return err
	}
	return encoder.Encode(update.DependencyBootstrapResponse{State: "installed", Receipt: &receipt, Reused: reused})
}

func activateBootstrap(flags *flag.FlagSet, args []string) error {
	manifest := flags.String("expect-manifest", "", "Approved release manifest SHA-256")
	node := flags.String("node-id", "", "Stable UUID for this agent")
	address := flags.String("address", "", "Local management IP for the agent listener")
	controller := flags.String("controller-certificate", "", "Pinned management TLS client certificate")
	packedTrust := flags.String("trust-file", "", "Raw Ed25519 public keys provided by management")
	kernel := flags.String("reboot-kernel", "", "Debian kernel selected in the approved installation receipt")
	rebootApproved := flags.Bool("approve-reboot", false, "Permit a one-time GRUB boot after the management receipt handshake")
	options := releaseTargetFlags(flags)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if !update.ValidID(*manifest) || !update.ValidChannel(options.channel) {
		return errors.New("provide the approved manifest and its release channel")
	}
	var keys []ed25519.PublicKey
	var err error
	if *packedTrust != "" && len(options.keyPaths) != 0 {
		return errors.New("choose --public-key or --trust-file")
	}
	if *packedTrust != "" {
		keys, err = bootstrapTrustFile(*packedTrust)
	} else {
		keys, err = readReleaseKeys(options.keyPaths)
	}
	if err != nil {
		return err
	}
	trust, err := boundedFile(*controller, 64<<10)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	encoder := json.NewEncoder(os.Stdout)
	reboot := update.BootstrapReboot{Kernel: *kernel, Approved: *rebootApproved}
	result, err := update.ActivateBootstrapAgent(ctx, *manifest, options.channel, *node, *address, trust, keys, reboot)
	if errors.Is(err, update.ErrBootstrapRebootApproval) {
		return encoder.Encode(update.BootstrapActivationSignal{Code: "reboot_approval_required"})
	}
	if errors.Is(err, update.ErrBootstrapBootloader) {
		return encoder.Encode(update.BootstrapActivationSignal{Code: "reboot_bootloader"})
	}
	if err != nil {
		return err
	}
	if err := encoder.Encode(result); err != nil || !result.Reboot {
		return err
	}
	ack, err := bufio.NewReaderSize(os.Stdin, 64).ReadSlice('\n')
	if err != nil || string(ack) != update.BootstrapRebootSignal {
		return errors.New("management did not confirm the stored enrollment receipt")
	}
	if err := update.ScheduleBootstrapReboot(ctx, result.Kernel); err != nil {
		return err
	}
	return encoder.Encode(update.BootstrapActivationSignal{Code: "reboot_scheduled"})
}
