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
			cmd := exec.CommandContext(ctx, "/usr/bin/systemctl", "start", "bbhyper-vm@"+definition.ID+".service")
			cmd.Stderr = os.Stderr
			return cmd.Run()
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
