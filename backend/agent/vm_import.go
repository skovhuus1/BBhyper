package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"runtime"
	"strconv"
	"time"

	"virtualization-platform/compute-engine"
)

type DiskImportQuery struct {
	Name   string                 `json:"name"`
	Export compute.VMImportExport `json:"export,omitzero"`
}

func (query DiskImportQuery) matches(source compute.DiskImportSource) bool {
	return source.Valid() && source.Recovery == (compute.RecoverySystemDisk{}) &&
		source.Name == query.Name && source.Export == query.Export
}

func (l Linux) PreviewDiskImport(ctx context.Context, _ string, query DiskImportQuery) (compute.DiskImportSource, error) {
	if !compute.VMImportReady() {
		return compute.DiskImportSource{}, VMError{"vm_import_unavailable"}
	}
	// Offline appliances may have only systemd's private control socket.
	args := []string{"vm-import-preview"}
	if query.Export == (compute.VMImportExport{}) {
		args = append(args, query.Name)
	} else {
		args = append(args, query.Export.ID, strconv.FormatInt(query.Export.Artifact.Bytes, 10), query.Export.Artifact.SHA256)
	}
	probe, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	sandbox := &systemServiceSandbox{privateTmp: true, stopOnCancel: true, resultLimit: 64 << 10}
	data, reason, err := runLocalSystemService(probe, defaultNodeUpdateTransactions, nil,
		18*time.Second, sandbox, "/usr/lib/bbhyper/bbhyper-compute", args...)
	if err != nil {
		slog.Warn("Cannot preview a disk for VM import", "error", err, "detail", reason)
		return compute.DiskImportSource{}, err
	}
	var result compute.DiskImportPreview
	if json.Unmarshal(data, &result) != nil {
		return compute.DiskImportSource{}, ErrProtocol
	}
	if result.ErrorCode != "" && result.Source == nil && compute.ValidVMImportError(result.ErrorCode) {
		return compute.DiskImportSource{}, VMError{result.ErrorCode}
	}
	if result.Source == nil || result.ErrorCode != "" || !query.matches(*result.Source) {
		return compute.DiskImportSource{}, ErrProtocol
	}
	return *result.Source, nil
}

func (l Linux) ImportVM(ctx context.Context, id string, spec compute.VMImportSpec) (compute.VMImportStatus, error) {
	_, memory := hostMemory()
	if spec.VCPUs > uint(runtime.NumCPU()) || (memory != nil && spec.MemoryMiB > uint64(*memory)>>20) {
		return compute.VMImportStatus{}, VMError{"vm_capacity"}
	}
	result, err := compute.DispatchVMImport(ctx, id, spec)
	if err != nil {
		if code := compute.VMImportErrorCode(err); code != "vm_import_failed" {
			err = VMError{code}
		}
	}
	return result, err
}

func (c *Client) PreviewDiskImport(ctx context.Context, agentID string, query DiskImportQuery) (compute.DiskImportSource, error) {
	var result compute.DiskImportSource
	if err := c.jsonOperation(ctx, agentID, "/v1/disk-imports/"+agentID+"/preview", query, &result); err != nil {
		return result, err
	}
	if !query.matches(result) {
		return compute.DiskImportSource{}, ErrProtocol
	}
	return result, nil
}

func (c *Client) ImportVM(ctx context.Context, agentID, id string, spec compute.VMImportSpec) (compute.VMImportStatus, error) {
	if !spec.Valid(id) {
		return compute.VMImportStatus{}, VMError{"invalid_vm_import"}
	}
	// The destination only needs the selected CPU profile. An older agent rejects new preview fields.
	spec.Source.Suggested.ModernCPU = false
	var result compute.VMImportStatus
	if err := c.jsonOperation(ctx, agentID, "/v1/disk-imports/"+id, spec, &result); err != nil {
		return result, err
	}
	if !result.Valid(id, spec.Source) {
		return compute.VMImportStatus{}, ErrProtocol
	}
	return result, nil
}
