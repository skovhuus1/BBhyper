package backup

import (
	"strings"
	"time"
	"unicode"
)

type RestoreCheckRequest struct {
	VerificationRequest
	RestoreCheckSettings
}

type RestoreCheckSettings struct {
	TimeoutSeconds uint16   `json:"timeoutSeconds"`
	Application    string   `json:"application,omitempty"`
	Arguments      []string `json:"arguments,omitempty"`
}

func (input RestoreCheckRequest) Valid() bool {
	return !input.Offsite && input.VerificationRequest.Valid() && input.RestoreCheckSettings.Valid()
}

func (input RestoreCheckSettings) Valid() bool {
	if input.TimeoutSeconds == 0 || input.TimeoutSeconds > 1800 ||
		len(input.Arguments) > 64 || len(input.Application) > 512 || strings.IndexFunc(input.Application, unicode.IsControl) >= 0 ||
		input.Application != strings.TrimSpace(input.Application) || (input.Application == "" && len(input.Arguments) != 0) {
		return false
	}
	size := 0
	for _, arg := range input.Arguments {
		size += len(arg)
		if size > 4096 || strings.ContainsRune(arg, 0) {
			return false
		}
	}
	return true
}

type RestoreReport struct {
	ID                      string    `json:"id"`
	RecoveryPointID         string    `json:"recoveryPointId"`
	ManifestSHA256          string    `json:"manifestSha256"`
	TestVMID                string    `json:"testVmId"`
	StartedAt               time.Time `json:"startedAt"`
	ReadyAt                 time.Time `json:"readyAt,omitzero"`
	FinishedAt              time.Time `json:"finishedAt"`
	BackupCompleted         bool      `json:"backupCompleted"`
	IntegrityVerified       bool      `json:"integrityVerified"`
	BootVerified            bool      `json:"bootVerified"`
	GuestAgentVerified      bool      `json:"guestAgentVerified"`
	RestoreTested           bool      `json:"restoreTested"`
	ApplicationHealthStatus string    `json:"applicationHealthStatus"`
	CleanupCompleted        bool      `json:"cleanupCompleted"`
	Error                   string    `json:"error,omitempty"`
	ErrorCode               string    `json:"errorCode,omitempty"`
}

func (report RestoreReport) valid() bool {
	return ValidID(report.ID) && ValidID(report.RecoveryPointID) && ValidID(report.TestVMID) &&
		digestPattern.MatchString(report.ManifestSHA256) && !report.StartedAt.IsZero() &&
		!report.FinishedAt.Before(report.StartedAt) &&
		(report.ReadyAt.IsZero() || (report.RestoreTested && !report.ReadyAt.Before(report.StartedAt) && !report.ReadyAt.After(report.FinishedAt))) &&
		(report.ApplicationHealthStatus == "not-run" || report.ApplicationHealthStatus == "passed" ||
			report.ApplicationHealthStatus == "failed") && (report.ErrorCode == "" || RestoreCheckFailure(report.ErrorCode)) &&
		(!report.RestoreTested || (report.IntegrityVerified && report.BootVerified && report.GuestAgentVerified))
}

type RestoreCheckStatus struct {
	State     string         `json:"state"`
	Report    *RestoreReport `json:"report,omitempty"`
	ErrorCode string         `json:"errorCode,omitempty"`
}

func (status RestoreCheckStatus) Valid(id string, input RestoreCheckRequest) bool {
	return input.Valid() && status.validForPoint(id, input.PointID, input.ManifestSHA256, input.Application)
}

func (status RestoreCheckStatus) validForPoint(id, point, digest, application string) bool {
	if !ValidID(id) {
		return false
	}
	if status.State == "pending" {
		return status.Report == nil && status.ErrorCode == ""
	}
	if status.Report != nil {
		report := status.Report
		if !report.valid() || report.Error != "" || !report.BackupCompleted || report.ID != id ||
			report.TestVMID == id || report.RecoveryPointID != point || report.ManifestSHA256 != digest ||
			report.ErrorCode != status.ErrorCode || (application == "" && report.ApplicationHealthStatus != "not-run") {
			return false
		}
	}
	switch status.State {
	case "completed":
		report := status.Report
		return status.ErrorCode == "" && report != nil && report.RestoreTested && report.CleanupCompleted &&
			(application == "" || report.ApplicationHealthStatus == "passed")
	case "failed":
		return RestoreCheckFailure(status.ErrorCode)
	default:
		return false
	}
}

func RestoreCheckFailure(code string) bool {
	switch code {
	case "backup_catalog_integrity", "backup_catalog_missing", "backup_repository_unavailable", "vm_firmware_unavailable",
		"vm_disk_capacity", "backup_check_failed", "backup_check_timeout", "backup_check_application_failed",
		"backup_check_cleanup_failed", "backup_check_unavailable", "backup_sftp_host_key", "vm_exercise_network_address":
		return true
	default:
		return false
	}
}
