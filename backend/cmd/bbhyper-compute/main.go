package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"virtualization-platform/compute-engine"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if runtime.GOOS != "linux" {
		return errors.New("BBHyper Compute requires a Linux host")
	}
	if len(args) == 0 {
		return errors.New("usage: bbhyper-compute <define|list|start|status|pause|resume|shutdown> [VM ID]")
	}
	switch args[0] {
	case "define":
		flags := flag.NewFlagSet("define", flag.ContinueOnError)
		definition := compute.Definition{Version: compute.Version, ID: compute.NewID()}
		flags.StringVar(&definition.Name, "name", "", "VM display name")
		flags.UintVar(&definition.VCPUs, "vcpus", 2, "Number of virtual CPUs")
		flags.Uint64Var(&definition.MemoryMiB, "ram", 2048, "VM RAM in MiB")
		flags.Uint64Var(&definition.DiskGiB, "disk", 20, "Virtual disk capacity in GiB")
		flags.StringVar(&definition.ISO, "iso", "", "ISO filename in "+compute.MediaDir)
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("unexpected VM definition arguments")
		}
		if definition.ISO != "" {
			if err := definition.Validate(); err != nil {
				return err
			}
			file, err := os.Lstat(filepath.Join(compute.MediaDir, definition.ISO))
			if err != nil || !file.Mode().IsRegular() {
				return errors.New("managed ISO is missing or is not a regular file")
			}
		}
		if err := compute.Save(compute.DefinitionsDir, definition); err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(definition)
	case "list":
		if len(args) != 1 {
			return errors.New("list does not take arguments")
		}
		definitions, err := compute.List(compute.DefinitionsDir)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(definitions)
	case "start", "status", "pause", "resume", "shutdown", "run":
		if len(args) != 2 || !compute.ValidID(args[1]) {
			return errors.New("provide a valid VM identifier")
		}
		definition, err := compute.Load(compute.DefinitionsDir, args[1])
		if err != nil {
			return err
		}
		switch args[0] {
		case "run":
			return compute.Run(ctx, definition)
		case "start":
			return start(ctx, definition.ID)
		case "status":
			status, err := compute.State(ctx, compute.SocketPath(definition.ID))
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(status)
		default:
			return compute.Apply(ctx, compute.SocketPath(definition.ID), args[0])
		}
	default:
		return errors.New("unknown compute command")
	}
}

func start(ctx context.Context, id string) error {
	unit := "bbhyper-vm@" + id + ".service"
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(startup, "/usr/bin/systemctl", "start", unit)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		state, err := compute.State(startup, compute.SocketPath(id))
		if err == nil && (state.Running || state.State == "paused") {
			return nil
		}
		if err := exec.CommandContext(startup, "/usr/bin/systemctl", "is-failed", "--quiet", unit).Run(); err == nil {
			return fmt.Errorf("%s failed before QMP became ready", unit)
		}
		select {
		case <-startup.Done():
			return fmt.Errorf("%s did not report an active VM through QMP: %w", unit, startup.Err())
		case <-ticker.C:
		}
	}
}
