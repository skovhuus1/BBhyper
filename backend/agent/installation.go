package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

type FinishInstallationInput struct {
	compute.ISOAttachment
	KeepISO bool `json:"keepISO,omitempty"`
}

func (input FinishInstallationInput) Valid() bool {
	return input.ISOAttachment.Valid() && (!input.KeepISO || input.Temporary)
}

func (l Linux) FinishInstallation(ctx context.Context, id string, input FinishInstallationInput) (VMResult, error) {
	var result VMResult
	err := compute.WithDefinitionLock(ctx, compute.DefinitionsDir, true, func() error {
		var err error
		result, err = finishInstallation(ctx, id, input, compute.DefinitionsDir, func(ref media.CacheReference) error {
			return ref.Pin(filepath.Join(compute.MediaDir, compute.MediaCacheName, ref.SHA256+".iso"))
		}, compute.EjectInstallation,
			func(ctx context.Context, id string) (compute.Status, error) {
				return compute.State(ctx, compute.SocketPath(id))
			})
		return err
	})
	return result, err
}

func finishInstallation(ctx context.Context, id string, input FinishInstallationInput, dir string,
	pin func(media.CacheReference) error,
	eject func(context.Context, compute.Definition) (compute.Status, error),
	currentState func(context.Context, string) (compute.Status, error),
) (VMResult, error) {
	if !ValidID(id) || !input.Valid() {
		return VMResult{}, VMError{"invalid_installation"}
	}
	machine, err := compute.Load(dir, id)
	if errors.Is(err, os.ErrNotExist) {
		return VMResult{}, VMError{"vm_not_found"}
	}
	if err != nil {
		return VMResult{}, err
	}
	attachment := input.ISOAttachment
	finished := machine.FinishedInstallation == attachment
	if !finished && machine.AttachedISO() != attachment {
		return VMResult{}, VMError{"vm_iso_changed"}
	}
	if !finished {
		if err := ensureVMStorageMoveIdle(dir, id); err != nil {
			return VMResult{}, err
		}
	}
	if machine.UbuntuAutoinstall && !finished {
		phase, err := compute.UbuntuInstallation(machine.ID)
		if err != nil || phase != compute.UbuntuVerified {
			return VMResult{}, VMError{"vm_autoinstall_pending"}
		}
	}
	if input.KeepISO {
		cacheID := machine.ISOCacheID
		if finished {
			cacheID = machine.FinishedCacheID
		}
		ref := media.CacheReference{ID: cacheID, SHA256: attachment.SHA256}
		if !ref.Valid() || pin(ref) != nil {
			return VMResult{}, VMError{"vm_iso_pin_unavailable"}
		}
	}
	if finished {
		state, err := currentState(ctx, id)
		return VMResult{ID: id, State: domainState(state.State)}, err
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
