package compute

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"virtualization-platform/host-os"
)

const managementGatewayHelper = "usr/lib/bbhyper/bbhyper-management-gateway"

var managementGatewayUnits = []string{
	"bbh-management-gateway.service",
	"bbh-management-gateway.timer",
	"bbh-management-gateway.socket",
	"bbh-management-gateway@.service",
}

// PrepareManagementGatewayRuntime installs new runtime files on existing hosts
// while their old updater continues to use its original archive layout.
func PrepareManagementGatewayRuntime(ctx context.Context) error {
	if os.Geteuid() != 0 {
		return errors.New("management gateway runtime preparation requires root")
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return WithDefinitionLock(ctx, "/usr/lib/bbhyper", true, func() error {
		if err := installManagementGatewayRuntime("/"); err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, "/usr/bin/systemctl", "enable", "--now", "bbh-management-gateway.timer", "bbh-management-gateway.socket")
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("activate management gateway recovery: %w: %s", err, output)
		}
		return nil
	})
}

func installManagementGatewayRuntime(root string) error {
	unitData := make([][]byte, len(managementGatewayUnits))
	for i, unit := range managementGatewayUnits {
		path := filepath.Join("etc/systemd/system", unit)
		data, err := hostos.ManagementGateway.ReadFile("rootfs/" + filepath.ToSlash(path))
		if err != nil {
			return err
		}
		unitData[i] = data
		target := filepath.Join(root, path)
		err = runtimeFile(target)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("check management gateway unit %s: %w", unit, err)
		}
		existing, err := os.ReadFile(target)
		if err != nil {
			return err
		}
		if !bytes.Equal(existing, data) {
			return fmt.Errorf("management gateway unit %s has local changes", unit)
		}
	}

	helper, err := hostos.ManagementGateway.ReadFile("rootfs/" + managementGatewayHelper)
	if err != nil {
		return err
	}
	target := filepath.Join(root, managementGatewayHelper)
	err = runtimeFile(target)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := installRuntimeFile(target, helper, 0755); err != nil {
			return err
		}
	case err != nil:
		return fmt.Errorf("check management gateway helper: %w", err)
	default:
		existing, err := os.ReadFile(target)
		if err != nil {
			return err
		}
		info, err := os.Stat(target)
		if err != nil {
			return err
		}
		if !bytes.Equal(existing, helper) || info.Mode() != 0755 {
			if err := writeRuntimeFile(target, helper, 0755, true); err != nil {
				return err
			}
		}
	}

	for i, unit := range managementGatewayUnits {
		if err := installRuntimeFile(filepath.Join(root, "etc/systemd/system", unit), unitData[i], 0644); err != nil {
			return err
		}
	}
	return nil
}
