package agent

import (
	"context"
	"errors"
	"os"

	"virtualization-platform/compute-engine"
)

func (l Linux) VMBackupTracking(ctx context.Context, vm string, _ struct{}) (compute.BackupTrackingReport, error) {
	retired, err := compute.DefinitionRetired(compute.DefinitionsDir, vm)
	if err != nil {
		return compute.BackupTrackingReport{}, err
	}
	if retired {
		return compute.BackupTrackingReport{}, VMError{"vm_not_found"}
	}
	definition, err := compute.Load(compute.DefinitionsDir, vm)
	if errors.Is(err, os.ErrNotExist) {
		return compute.BackupTrackingReport{}, VMError{"vm_not_found"}
	}
	if err != nil {
		return compute.BackupTrackingReport{}, err
	}
	return compute.ReadBackupTracking(ctx, definition)
}

func (c *Client) VMBackupTracking(ctx context.Context, agentID, vm string) (compute.BackupTrackingReport, error) {
	if !ValidID(agentID) || !ValidID(vm) {
		return compute.BackupTrackingReport{}, VMError{"vm_not_found"}
	}
	var result compute.BackupTrackingReport
	err := c.jsonOperation(ctx, agentID, "/v1/vms/"+vm+"/backup-tracking", struct{}{}, &result)
	if err == nil && !result.Valid(vm) {
		return compute.BackupTrackingReport{}, ErrProtocol
	}
	return result, err
}
