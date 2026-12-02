package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const restoreReports = "restore-checks"

type RestoreReport struct {
	ID                      string    `json:"id"`
	RecoveryPointID         string    `json:"recoveryPointId"`
	ManifestSHA256          string    `json:"manifestSha256"`
	TestVMID                string    `json:"testVmId"`
	StartedAt               time.Time `json:"startedAt"`
	FinishedAt              time.Time `json:"finishedAt"`
	BackupCompleted         bool      `json:"backupCompleted"`
	IntegrityVerified       bool      `json:"integrityVerified"`
	BootVerified            bool      `json:"bootVerified"`
	GuestAgentVerified      bool      `json:"guestAgentVerified"`
	RestoreTested           bool      `json:"restoreTested"`
	ApplicationHealthStatus string    `json:"applicationHealthStatus"`
	CleanupCompleted        bool      `json:"cleanupCompleted"`
	Error                   string    `json:"error,omitempty"`
}

func (report RestoreReport) valid() bool {
	return ValidID(report.ID) && ValidID(report.RecoveryPointID) && ValidID(report.TestVMID) &&
		digestPattern.MatchString(report.ManifestSHA256) && !report.StartedAt.IsZero() &&
		!report.FinishedAt.Before(report.StartedAt) &&
		(report.ApplicationHealthStatus == "not-run" || report.ApplicationHealthStatus == "passed" ||
			report.ApplicationHealthStatus == "failed") &&
		(!report.RestoreTested || (report.IntegrityVerified && report.BootVerified && report.GuestAgentVerified))
}

func (r *Repository) SaveRestoreReport(report RestoreReport) error {
	if !report.valid() {
		return ErrIntegrity
	}
	err := r.root.Mkdir(restoreReports, 0700)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	root, dir, err := r.openRestoreReports()
	if err != nil {
		return err
	}
	defer root.Close()
	defer dir.Close()
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	fd, err := unix.Openat(int(dir.Fd()), ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), "restore check report")
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	name := report.RecoveryPointID + "-" + report.ID + ".json"
	path := fmt.Sprintf("/proc/self/fd/%d", fd)
	if err := unix.Linkat(unix.AT_FDCWD, path, int(dir.Fd()), name, unix.AT_SYMLINK_FOLLOW); err != nil {
		return err
	}
	if err := dir.Sync(); err != nil {
		return err
	}
	return r.dir.Sync()
}

func (r *Repository) RestoreReports(point *Point) ([]RestoreReport, error) {
	reports := make([]RestoreReport, 0)
	root, dir, err := r.openRestoreReports()
	if errors.Is(err, os.ErrNotExist) {
		return reports, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	prefix := point.Manifest.ID + "-"
	for _, entry := range entries {
		id, ok := strings.CutPrefix(entry.Name(), prefix)
		if !ok {
			continue
		}
		id, ok = strings.CutSuffix(id, ".json")
		if !ok || !ValidID(id) {
			continue
		}
		raw, err := readMetadata(root, entry.Name(), maxManifest)
		if err != nil {
			return nil, err
		}
		var report RestoreReport
		if err := json.Unmarshal(raw, &report); err != nil || !report.valid() ||
			report.ID != id || report.RecoveryPointID != point.Manifest.ID || report.ManifestSHA256 != point.SHA256 {
			return nil, ErrIntegrity
		}
		reports = append(reports, report)
	}
	slices.SortFunc(reports, func(a, b RestoreReport) int {
		if order := b.StartedAt.Compare(a.StartedAt); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	return reports, nil
}

func (r *Repository) openRestoreReports() (*os.Root, *os.File, error) {
	entry, err := r.root.Lstat(restoreReports)
	if err != nil {
		return nil, nil, err
	}
	if !entry.IsDir() {
		return nil, nil, ErrRepository
	}
	root, err := r.root.OpenRoot(restoreReports)
	if err != nil {
		return nil, nil, err
	}
	dir, err := privateDirectory(root)
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	return root, dir, nil
}
