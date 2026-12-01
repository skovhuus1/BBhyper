package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"

	"virtualization-platform/compute-engine"
	"virtualization-platform/container-engine"
)

func manageContainers(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: bbhyper-compute container <prepare|templates|list|create|start|stop|freeze|thaw|clone|delete>")
	}
	output := json.NewEncoder(os.Stdout)
	switch args[0] {
	case "prepare", "templates", "list":
		if len(args) != 1 {
			return container.ErrInvalid
		}
		switch args[0] {
		case "prepare":
			return container.Prepare(ctx)
		case "templates":
			return output.Encode(container.Templates())
		default:
			status, err := container.List(ctx)
			if err != nil {
				return err
			}
			return output.Encode(status)
		}
	case "check-start":
		if len(args) != 2 {
			return container.ErrInvalid
		}
		return container.CheckStart(args[1])
	case "run-job":
		if len(args) != 2 {
			return container.ErrInvalid
		}
		return container.RunJob(ctx, args[1])
	}
	request := container.Request{Action: container.Action(args[0])}
	options := flag.NewFlagSet(args[0], flag.ContinueOnError)
	id := options.String("id", "", "Managed container UUID")
	operation := options.String("operation-id", "", "Operation UUID for safe retries")
	switch request.Action {
	case container.Create, container.Clone:
		options.StringVar(&request.Name, "name", "", "Container display name")
		options.BoolVar(&request.Privileged, "privileged", false, "Use privileged container isolation")
		options.BoolVar(&request.Confirmed, "confirm", false, "Confirm privileged container creation")
		if request.Action == container.Create {
			options.StringVar(&request.Template, "template", "", "Local root filesystem template")
		} else {
			options.StringVar(&request.Source, "source", "", "Stopped source container UUID")
		}
	case container.Delete:
		options.StringVar(&request.Name, "name", "", "Exact container name")
		options.BoolVar(&request.Confirmed, "confirm", false, "Confirm permanent removal of container files")
	case container.Start, container.Stop, container.Freeze, container.Thaw:
	default:
		return container.ErrInvalid
	}
	if err := options.Parse(args[1:]); err != nil {
		return err
	}
	if options.NArg() != 0 {
		return container.ErrInvalid
	}
	if request.Action == container.Create || request.Action == container.Clone {
		if *id == "" {
			*id = compute.NewID()
		}
		if *operation == "" {
			*operation = *id
		}
	} else if *operation == "" {
		*operation = compute.NewID()
	}
	result, err := container.Apply(ctx, *id, *operation, request)
	if err != nil {
		return err
	}
	return output.Encode(result)
}
