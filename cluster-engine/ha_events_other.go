//go:build !linux

package cluster

import "context"

func ReadLocalHAEvents(context.Context, string, HAEventCursor) (*HAEventPage, error) { return nil, nil }
