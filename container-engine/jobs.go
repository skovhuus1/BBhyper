package container

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"virtualization-platform/compute-engine"
)

const (
	JobDir       = "/var/lib/bbhyper/lxc-jobs"
	JobUnknown   = "container_result_unknown"
	MaxTemplates = 512
)

type JobSpec struct {
	ContainerID string `json:"containerId"`
	Request
	TargetPrivileged bool `json:"targetPrivileged"`
}

type JobInput struct {
	JobSpec
	Attempt int `json:"attempt"`
}

func (job JobInput) Valid(id string) bool {
	if !compute.ValidID(id) || !job.Request.Valid(job.ContainerID) || job.Attempt < 1 {
		return false
	}
	return !job.Action.Provisions() || (job.ContainerID == id && job.TargetPrivileged == job.Privileged)
}

type JobStatus struct {
	State     string  `json:"state"`
	Result    *Result `json:"result,omitempty"`
	ErrorCode string  `json:"errorCode,omitempty"`
}

func (status JobStatus) Valid(job JobInput) bool {
	switch status.State {
	case "pending":
		return status.Result == nil && status.ErrorCode == ""
	case "completed":
		return status.Result != nil && status.Result.ID == job.ContainerID &&
			status.Result.State == job.Action.ResultState() && status.ErrorCode == ""
	case "failed":
		return status.Result == nil && ValidJobError(status.ErrorCode)
	default:
		return false
	}
}

func ValidJobError(code string) bool {
	switch code {
	case "invalid_container", "container_conflict", "container_name_changed", "container_not_found",
		"container_state", "container_template_unavailable", "container_unavailable",
		"container_capacity", "container_privilege_changed", JobUnknown:
		return true
	default:
		return false
	}
}

func JobError(err error) string {
	switch {
	case errors.Is(err, ErrInvalid):
		return "invalid_container"
	case errors.Is(err, ErrConflict):
		return "container_conflict"
	case errors.Is(err, ErrName):
		return "container_name_changed"
	case errors.Is(err, ErrNotFound):
		return "container_not_found"
	case errors.Is(err, ErrState):
		return "container_state"
	case errors.Is(err, ErrTemplate):
		return "container_template_unavailable"
	case errors.Is(err, ErrUnavailable):
		return "container_unavailable"
	case errors.Is(err, ErrCapacity):
		return "container_capacity"
	case errors.Is(err, ErrPrivilege):
		return "container_privilege_changed"
	default:
		return JobUnknown
	}
}

type jobReceipt struct {
	Attempt int `json:"attempt"`
	JobStatus
}

func JobReady() bool {
	if !Available() || trustedDirectory(JobDir) != nil {
		return false
	}
	_, err := os.Stat("/etc/systemd/system/bbhyper-container-job@.service")
	return err == nil
}

func Dispatch(ctx context.Context, id string, input JobInput) (JobStatus, error) {
	if !input.Valid(id) {
		return JobStatus{}, ErrInvalid
	}
	if !JobReady() {
		return JobStatus{}, ErrUnavailable
	}
	var status JobStatus
	err := compute.WithDefinitionLock(ctx, JobDir, true, func() error {
		path := filepath.Join(JobDir, id+".json")
		var saved JobInput
		err := readRecord(path, &saved)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if err := writeRecord(path, input); err != nil {
				return err
			}
			saved = input
		case err != nil:
			return err
		case !saved.Valid(id) || saved.JobSpec != input.JobSpec:
			return ErrConflict
		}
		outcome, err := readJobReceipt(id, saved)
		if err != nil {
			return err
		}
		if outcome.Attempt == saved.Attempt {
			if outcome.ErrorCode != JobUnknown || input.Attempt <= saved.Attempt {
				status = outcome.JobStatus
				return nil
			}
			// A management resume may retry only an unconfirmed outcome.
			if err := writeRecord(path, input); err != nil {
				return err
			}
		}
		if err := run(ctx, "/usr/bin/systemctl", "--no-block", "start", "bbhyper-container-job@"+id+".service"); err != nil {
			return err
		}
		status = JobStatus{State: "pending"}
		return nil
	})
	return status, err
}

func RunJob(ctx context.Context, id string) error {
	if !compute.ValidID(id) || trustedDirectory(JobDir) != nil {
		return ErrInvalid
	}
	var input JobInput
	if err := readRecord(filepath.Join(JobDir, id+".json"), &input); err != nil {
		return err
	}
	if !input.Valid(id) {
		return ErrInvalid
	}
	outcome, err := readJobReceipt(id, input)
	if err != nil || outcome.Attempt == input.Attempt {
		return err
	}
	result, err := apply(ctx, input.ContainerID, id, input.Request, &input.TargetPrivileged)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	status := JobStatus{State: "completed", Result: &result}
	if err != nil {
		status = JobStatus{State: "failed", ErrorCode: JobError(err)}
	}
	return writeRecord(filepath.Join(JobDir, id+".result"), jobReceipt{Attempt: input.Attempt, JobStatus: status})
}

func readJobReceipt(id string, input JobInput) (jobReceipt, error) {
	var r jobReceipt
	err := readRecord(filepath.Join(JobDir, id+".result"), &r)
	if errors.Is(err, os.ErrNotExist) {
		return jobReceipt{}, nil
	}
	if err != nil {
		return jobReceipt{}, err
	}
	if r.Attempt < 1 || r.Attempt > input.Attempt || !r.JobStatus.Valid(input) || r.State == "pending" {
		return jobReceipt{}, ErrConflict
	}
	return r, nil
}
