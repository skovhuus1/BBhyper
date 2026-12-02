package backup

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
)

const restoreReports = "restore-checks"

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
	name := report.RecoveryPointID + "-" + report.ID + ".json"
	if err := publishMetadata(dir, name, data); err != nil {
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
		report, err := readRestoreReport(root, point, id)
		if err != nil {
			return nil, err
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

func (r *Repository) LoadRestoreReport(point *Point, id string) (RestoreReport, error) {
	if !ValidID(id) {
		return RestoreReport{}, ErrIntegrity
	}
	root, dir, err := r.openRestoreReports()
	if err != nil {
		return RestoreReport{}, err
	}
	defer root.Close()
	defer dir.Close()
	return readRestoreReport(root, point, id)
}

func readRestoreReport(root *os.Root, point *Point, id string) (RestoreReport, error) {
	raw, err := readMetadata(root, point.Manifest.ID+"-"+id+".json", maxManifest)
	if err != nil {
		return RestoreReport{}, err
	}
	var report RestoreReport
	if err := json.Unmarshal(raw, &report); err != nil || !report.valid() ||
		report.ID != id || report.RecoveryPointID != point.Manifest.ID || report.ManifestSHA256 != point.SHA256 {
		return RestoreReport{}, ErrIntegrity
	}
	return report, nil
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
