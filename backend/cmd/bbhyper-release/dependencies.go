package main

import (
	"encoding/json"
	"errors"
	"flag"
	"os"

	"virtualization-platform/update-engine"
)

func dependenciesManifest(flags *flag.FlagSet, args []string) error {
	directory := flags.String("directory", ".", "Local Debian repository with Packages and pool files")
	profile := flags.String("packages", "", "File with the requested Debian package names")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *profile == "" {
		return errors.New("provide the target package list with --packages")
	}
	list, err := os.Open(*profile)
	if err != nil {
		return err
	}
	defer list.Close()
	packages, err := update.ReadDependencyTargets(list)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(*directory)
	if err != nil {
		return err
	}
	defer root.Close()
	manifest, err := update.CreateDependenciesManifest(root, packages)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(manifest)
}
