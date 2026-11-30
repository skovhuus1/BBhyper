package proxmoxpbs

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
		return providers.Snapshot{}, fmt.Errorf("read PBS version: %w", err)
	}
	var stores []struct {
		Store string `json:"store"`
	}
	if err := a.client.Get(ctx, "/admin/datastore", &stores); err != nil {
		return providers.Snapshot{}, fmt.Errorf("read PBS datastores: %w", err)
	}
	snapshot := providers.Snapshot{Version: version, Resources: make([]providers.Resource, 0, len(stores))}
	for _, store := range stores {
		if store.Store == "" {
			return providers.Snapshot{}, errors.New("PBS datastore has no identifier")
		}
		snapshot.Resources = append(snapshot.Resources, providers.Resource{
			Kind: "backup-datastore", ExternalID: store.Store, Name: store.Store, Status: "unknown",
		})
	}
	return snapshot, nil
}
