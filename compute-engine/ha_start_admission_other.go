//go:build !linux

package compute

import "context"

func CommitLiveMemoryEdit(context.Context, string, Definition) error {
	return ErrVMHAAdmissionUnavailable
}
