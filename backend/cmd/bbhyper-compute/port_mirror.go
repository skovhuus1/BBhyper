package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

	"virtualization-platform/network-engine"
)

func managePortMirror(ctx context.Context, args []string) error {
	if os.Geteuid() != 0 {
		return errors.New("port mirroring requires a host administrator")
	}
	if len(args) == 0 {
		return errors.New("usage: bbhyper-compute network mirror preview|apply|stop")
	}
	flags := flag.NewFlagSet("network mirror "+args[0], flag.ContinueOnError)
	switch args[0] {
	case "preview":
		var request network.PortMirror
		flags.StringVar(&request.ID, "id", "", "Unique mirror identifier")
		flags.StringVar(&request.SourceVM, "source", "", "Source VM ID")
		sourceSlot := flags.Uint("source-slot", 0, "Source adapter slot")
		flags.StringVar(&request.AnalyzerVM, "analyzer", "", "Analysis VM ID")
		analyzerSlot := flags.Uint("analyzer-slot", 0, "Dedicated analysis adapter slot")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *sourceSlot > network.MaxAdditionalNetworkAdapterSlot ||
			*analyzerSlot > network.MaxAdditionalNetworkAdapterSlot {
			return errors.New("provide valid source and analyzer adapters")
		}
		request.SourceSlot, request.AnalyzerSlot = uint8(*sourceSlot), uint8(*analyzerSlot)
		plan, err := network.PreviewPortMirror(ctx, request)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(plan)
	case "apply":
		if len(args) != 1 {
			return errors.New("pass the approved mirror preview on standard input")
		}
		decoder := json.NewDecoder(io.LimitReader(os.Stdin, 4097))
		decoder.DisallowUnknownFields()
		var plan network.PortMirrorPlan
		if err := decoder.Decode(&plan); err != nil {
			return err
		}
		if !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) {
			return errors.New("expected exactly one mirror preview")
		}
		return network.ApplyPortMirror(ctx, plan)
	case "stop":
		id := flags.String("id", "", "Active mirror identifier")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("provide the identifier of the mirror to stop")
		}
		return network.StopPortMirror(ctx, *id)
	default:
		return errors.New("unknown port mirroring command")
	}
}
