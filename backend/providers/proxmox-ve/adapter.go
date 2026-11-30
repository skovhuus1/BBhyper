package proxmoxve

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"virtualization-platform/backend/providers"
)

type Adapter struct {
	client *providers.Client
}

func New(client *providers.Client) Adapter {
	return Adapter{client: client}
}

func (a Adapter) Discover(ctx context.Context) (providers.Snapshot, error) {
	version, err := a.client.Version(ctx)
	if err != nil {
		return providers.Snapshot{}, fmt.Errorf("read PVE version: %w", err)
	}
	var clusterStatus []struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	var clusterName *string
	if err := a.client.Get(ctx, "/cluster/status", &clusterStatus); err != nil {
		var httpErr *providers.HTTPError
		if !errors.As(err, &httpErr) || httpErr.Status != http.StatusForbidden {
			return providers.Snapshot{}, fmt.Errorf("read PVE cluster status: %w", err)
		}
	}
	for _, entry := range clusterStatus {
		if entry.Type == "cluster" && entry.Name != "" {
			name := entry.Name
			clusterName = &name
			break
		}
	}
	var records []struct {
		ID       string   `json:"id"`
		Type     string   `json:"type"`
		Name     string   `json:"name"`
		Node     string   `json:"node"`
		Storage  string   `json:"storage"`
		Status   string   `json:"status"`
		VMID     *int     `json:"vmid"`
		Template int      `json:"template"`
		CPU      *float64 `json:"cpu"`
		MaxCPU   *float64 `json:"maxcpu"`
		Mem      *int64   `json:"mem"`
		MaxMem   *int64   `json:"maxmem"`
		Disk     *int64   `json:"disk"`
		MaxDisk  *int64   `json:"maxdisk"`
	}
	if err := a.client.Get(ctx, "/cluster/resources", &records); err != nil {
		return providers.Snapshot{}, fmt.Errorf("read PVE inventory: %w", err)
	}
	snapshot := providers.Snapshot{Version: version, ClusterName: clusterName, Resources: make([]providers.Resource, 0, len(records))}
	for _, record := range records {
		var kind, name string
		switch record.Type {
		case "node":
			kind, name = "host", record.Node
		case "qemu":
			kind, name = "vm", record.Name
		case "lxc":
			kind, name = "container", record.Name
		case "storage":
			kind, name = "storage", record.Storage
		default:
			continue
		}
		if record.ID == "" {
			return providers.Snapshot{}, errors.New("PVE inventory contains a resource without an ID")
		}
		if name == "" {
			name = record.ID
		}
		status := record.Status
		if status == "" {
			status = "unknown"
		}
		snapshot.Resources = append(snapshot.Resources, providers.Resource{
			Kind: kind, Name: name, ExternalID: record.ID, Node: record.Node, Status: status,
			VMID: record.VMID, IsTemplate: record.Template != 0,
			CPUFraction: record.CPU, CPUCapacity: record.MaxCPU,
			MemoryBytes: record.Mem, TotalMemory: record.MaxMem, DiskBytes: record.Disk, TotalDisk: record.MaxDisk,
		})
	}
	return snapshot, nil
}
