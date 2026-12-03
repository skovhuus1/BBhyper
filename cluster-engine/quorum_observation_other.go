//go:build !linux

package cluster

import (
	"context"
	"time"
)

func ObserveLocalQuorum(context.Context, string) QuorumObservation {
	return QuorumObservation{State: QuorumUnconfigured, ObservedAt: time.Now().UTC()}
}
