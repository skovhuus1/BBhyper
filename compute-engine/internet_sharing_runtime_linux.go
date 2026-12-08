package compute

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"virtualization-platform/host-os"
	"virtualization-platform/network-engine"
)

func PrepareInternetSharingRuntime(ctx context.Context) error {
	if !network.InternetSharingInstalled() {
		return nil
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
