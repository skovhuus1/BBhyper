package agent

import (
	"context"
	"errors"
	"os"

	"virtualization-platform/compute-engine"
)

func (l Linux) FinishInstallation(ctx context.Context, id string, attachment compute.ISOAttachment) (VMResult, error) {
	return finishInstallation(ctx, id, attachment, compute.DefinitionsDir, compute.EjectInstallation,
		func(ctx context.Context, id string) (compute.Status, error) {
			return compute.State(ctx, compute.SocketPath(id))
		})
}

func finishInstallation(ctx context.Context, id string, attachment compute.ISOAttachment, dir string,
	eject func(context.Context, compute.Definition) (compute.Status, error),
	currentState func(context.Context, string) (compute.Status, error),
) (VMResult, error) {
	if !ValidID(id) || !attachment.Valid() {
		return VMResult{}, VMError{"invalid_installation"}
	}
	machine, err := compute.Load(dir, id)
	if errors.Is(err, os.ErrNotExist) {
		return VMResult{}, VMError{"vm_not_found"}
	}
	if err != nil {
		return VMResult{}, err
	}
	if machine.FinishedInstallation == attachment {
		state, err := currentState(ctx, id)
		return VMResult{ID: id, State: domainState(state.State)}, err
	}
	if machine.AttachedISO() != attachment {
		return VMResult{}, VMError{"vm_iso_changed"}
	}
	state, err := eject(ctx, machine)
	switch {
	case errors.Is(err, compute.ErrMediaMismatch):
		return VMResult{}, VMError{"vm_iso_changed"}
	case errors.Is(err, compute.ErrMediaLocked):
		return VMResult{}, VMError{"vm_iso_locked"}
	case err != nil:
		return VMResult{}, err
	}
	if err := compute.RecordInstallationFinished(dir, machine); err != nil {
		return VMResult{}, err
	}
	return VMResult{ID: id, State: domainState(state.State)}, nil
}
