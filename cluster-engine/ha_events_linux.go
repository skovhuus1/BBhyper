//go:build linux

package cluster

import (
	"context"
	"os"
)

func ReadLocalHAEvents(ctx context.Context, node string, after HAEventCursor) (*HAEventPage, error) {
	if !uuidPattern.MatchString(node) || !after.Valid() {
		return nil, ErrHAProtectionInvalid
	}
	if _, err := os.Lstat(hostQuorumObserverDir); os.IsNotExist(err) {
		return nil, nil
	}
	store, client, clusterID, err := openHAObserver(ctx, "")
	if err != nil {
		return nil, err
	}
	defer client.Close()
	page, err := store.readHAEventPage(ctx, clusterID, node, after)
	if err != nil {
		return nil, err
	}
	return &page, nil
}
