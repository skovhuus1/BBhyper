package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/auth"
	"virtualization-platform/storage-engine"
)

const (
	ChangeMultipath           = "storage.multipath.path"
	ChangeMultipathPermission = "storage.multipath.manage"
)

var (
	ErrMultipathBusy        = errors.New("another operation is active for this multipath LUN")
	ErrMultipathUnsupported = errors.New("the host has not verified this LUN and path")
	ErrMultipathResume      = errors.New("the path operation is not awaiting recovery")
)

func (s *Service) SubmitMultipathChange(ctx context.Context, actor auth.User, hostID, id string,
	change storage.MultipathPathChange, confirmation string,
) (Job, error) {
	if !agent.ValidID(hostID) || !agent.ValidID(id) || !change.Valid() || (change.Action == "fail" && confirmation != change.Path) {
		return Job{}, ErrInvalid
	}
	path := map[string]string{"name": change.Path, "revision": change.Revision}
	lun := map[string]any{"wwid": change.WWID, "managed": true, "paths": []any{path}}
	multipath := map[string]any{"state": "available", "maps": []any{lun}}
	query, err := json.Marshal(map[string]any{"multipath": multipath})
	if err != nil {
		return Job{}, err
	}
	return s.submitHostStorageJob(ctx, actor, hostID, id, ChangeMultipath, string(query), "jobs_active_multipath_change",
		change, ErrMultipathUnsupported, ErrMultipathBusy)
}

func (s *Service) ResumeMultipathChange(ctx context.Context, actor auth.User, id string) error {
	return s.resumeRecoverableHostJob(ctx, actor, id, ChangeMultipath, "", ErrMultipathResume)
}

func (s *Service) runMultipathChange(ctx context.Context, job Job) (storage.MultipathPathResult, error) {
	var input storage.MultipathPathChange
	if err := json.Unmarshal(job.Request, &input); err != nil || !input.Valid() {
		return storage.MultipathPathResult{}, agent.VMError{Code: "invalid_multipath_change"}
	}
	if s.changeMultipath == nil {
		return storage.MultipathPathResult{}, agent.VMError{Code: "multipath_unavailable"}
	}
	work, cancel := context.WithTimeout(ctx, 43*time.Second)
	defer cancel()
	return s.changeMultipath(work, job.OrganizationID, job.HostID, job.ID, input)
}
