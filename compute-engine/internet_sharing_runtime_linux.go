package compute

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"virtualization-platform/host-os"
	"virtualization-platform/network-engine"
)

//go:embed nat-bundle/*
var natBundle embed.FS

func PrepareInternetSharingDependencies(ctx context.Context) error {
	if network.InternetSharingInstalled() {
		return nil
	}
	if os.Geteuid() != 0 {
		return os.ErrPermission
	}
	for _, role := range []string{"backup-only", "quorum-only"} {
		if _, err := os.Stat("/etc/bbhyper/" + role); !errors.Is(err, os.ErrNotExist) {
			return errors.New("guest networking needs a compute host")
		}
	}
	dir, err := os.MkdirTemp("/var/tmp", "bbh-internet-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	// Only the two authenticated packages included in the signed appliance.
	// Avoid network access, package upgrades and changes to APT configuration.
	var packages []string
	for _, name := range []string{"libslirp0", "slirp4netns"} {
		if name == "libslirp0" {
			status, err := exec.CommandContext(ctx, "/usr/bin/dpkg-query", "-W", "-f=$"+"{db:Status-Status}", name).Output()
			if err == nil && string(status) == "installed" {
				continue
			}
		}
		data, err := natBundle.ReadFile("nat-bundle/" + name + ".deb")
		if err != nil {
			return fmt.Errorf("offline Debian package %s unavailable: %w", name, err)
		}
		path := filepath.Join(dir, name+".deb")
		if err := os.WriteFile(path, data, 0600); err != nil {
			return err
		}
		packages = append(packages, path)
	}
	for _, options := range [][]string{{"--no-act", "--install"}, {"--refuse-downgrade", "--install"}} {
		command := exec.CommandContext(ctx, "/usr/bin/dpkg", append(options, packages...)...)
		command.Env = []string{"LANG=C", "DEBIAN_FRONTEND=noninteractive", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
		command.WaitDelay = time.Second
		if output, err := command.CombinedOutput(); err != nil {
			return fmt.Errorf("offline Internet sharing dependencies: %w: %s", err, output)
		}
	}
	if !network.InternetSharingInstalled() {
		return errors.New("slirp4netns missing after offline installation")
	}
	return nil
}

func PrepareInternetSharingRuntime(ctx context.Context) error {
	if err := PrepareInternetSharingDependencies(ctx); err != nil {
		return err
	}
	const unit = "bbh-guest-internet.service"
	const path = "/etc/systemd/system/" + unit
	if err := runtimeFile(path); errors.Is(err, os.ErrNotExist) {
		if err := installRuntimeFile(path, hostos.InternetSharingUnit, 0644); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if data, err := os.ReadFile(path); err != nil {
		return err
	} else if !bytes.Equal(data, hostos.InternetSharingUnit) {
		return errors.New("the guest Internet sharing service has local changes")
	}
	command := exec.CommandContext(ctx, "/usr/bin/systemctl", "--no-block", "enable", "--now", unit)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("activate guest Internet sharing: %w: %s", err, output)
	}
	return nil
}
