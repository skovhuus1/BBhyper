//go:build !linux

package agent

func newReplicaPeer() *replicaPeer { return nil }
func replicaPeerReady() bool       { return false }
