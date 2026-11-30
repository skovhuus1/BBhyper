package proxmoxpdm

import (
	"context"
	"errors"
	"fmt"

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
		return providers.Snapshot{}, fmt.Errorf("read PDM version: %w", err)
	}
	var remotes []struct {
		ID   string `json:"id"`
		Type string `json:"type"`
	}
	if err := a.client.Get(ctx, "/remotes/remote", &remotes); err != nil {
		return providers.Snapshot{}, fmt.Errorf("read PDM remotes: %w", err)
	}
	snapshot := providers.Snapshot{Version: version, Resources: make([]providers.Resource, 0, len(remotes))}
	for _, remote := range remotes {
		if remote.ID == "" {
			return providers.Snapshot{}, errors.New("PDM remote has no identifier")
		}
		snapshot.Resources = append(snapshot.Resources, providers.Resource{
			Kind: "remote", ExternalID: remote.ID, Name: remote.ID, Subtype: remote.Type, Status: "unknown",
		})
	}
	return snapshot, nil
}
