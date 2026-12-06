package update

import (
	"errors"
	"time"
)

var (
	ErrHostRestartChanged = errors.New("the approved host restart no longer matches this boot")
	ErrHostRestartPending = errors.New("another host restart is pending")
	ErrHostRestartUpdate  = errors.New("an offline update has reserved the next boot")
)

type HostRestartCommand struct {
	OperationID string `json:"operationId"`
	BootID      string `json:"bootId"`
}

func (c HostRestartCommand) Valid() bool {
	return validBootID(c.OperationID) && validBootID(c.BootID)
}

type HostRestartReceipt struct {
	HostRestartCommand
	ApprovedAt time.Time `json:"approvedAt"`
	State      string    `json:"state"`
	NewBootID  string    `json:"newBootId,omitempty"`
	Code       string    `json:"code,omitempty"`
}

func (r HostRestartReceipt) Valid() bool {
	if !r.HostRestartCommand.Valid() || r.ApprovedAt.IsZero() {
		return false
	}
	switch r.State {
	case "completed":
		return validBootID(r.NewBootID) && r.NewBootID != r.BootID && r.Code == ""
	case "scheduled", "requested":
		return r.NewBootID == "" && r.Code == ""
	case "failed":
		return r.NewBootID == "" && (r.Code == "host_restart_failed" ||
			r.Code == "host_restart_workloads_active" || r.Code == "host_restart_backup_active" ||
			r.Code == "host_restart_update_pending" || r.Code == "host_restart_ha_guard")
	default:
		return false
	}
}

type HostRestartResponse struct {
	Receipt *HostRestartReceipt `json:"receipt,omitempty"`
	Code    string              `json:"code,omitempty"`
}
