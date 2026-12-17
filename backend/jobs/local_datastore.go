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
	ChangeLocalDatastore     = "storage.local.change"
	LocalDatastorePermission = "storage.local.manage"
)

var (
	ErrLocalDatastoreUnsupported = errors.New("the host does not manage local datastores")
	ErrLocalDatastoreBusy        = errors.New("the host already has a local datastore change")
	ErrLocalDatastoreResume      = errors.New("the storage change does not await recovery")
)

func (s *Service) SubmitLocalDatastoreChange(ctx context.Context, actor auth.User, hostID, id, confirmation string, change storage.LocalDatastoreChange) (Job, error) {
	if !agent.ValidID(hostID) || !agent.ValidID(id) || !change.Valid() || confirmation != change.Confirmation() || change.ReplaceID == id {
		return Job{}, ErrInvalid
	}
	return s.submitHostStorageJob(ctx, actor, hostID, id, ChangeLocalDatastore, `{"localDatastoreManagement":true}`,
		"jobs_active_local_datastore_change", change, ErrLocalDatastoreUnsupported, ErrLocalDatastoreBusy)
}

func (s *Service) ResumeLocalDatastoreChange(ctx context.Context, actor auth.User, id string) error {
	return s.resumeRecoverableHostJob(ctx, actor, id, ChangeLocalDatastore, "", ErrLocalDatastoreResume)
}

func (s *Service) runLocalDatastoreChange(ctx context.Context, job Job) (agent.LocalDatastoreResult, error) {
	var change storage.LocalDatastoreChange
	if err := json.Unmarshal(job.Request, &change); err != nil || !change.Valid() {
		return agent.LocalDatastoreResult{}, agent.VMError{Code: "invalid_local_datastore_change"}
	}
	if s.changeLocalDatastore == nil {
		return agent.LocalDatastoreResult{}, agent.VMError{Code: "local_datastore_unsupported"}
	}
	work, cancel := context.WithTimeout(ctx, agent.LocalDatastoreTimeout+25*time.Second)
	defer cancel()
	return s.changeLocalDatastore(work, job.OrganizationID, job.HostID, job.ID, change)
}
