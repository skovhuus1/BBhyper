package storage

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	compressionReceipt = "org.bbhyper:compression-request"
	snapshotReceipt    = "org.bbhyper:snapshot-request"
	datasetColumns     = "name,guid,type,compression,used,available,referenced,volsize"
)

var (
	ErrZFSDatasetChanged = errors.New("ZFS dataset identity or compression changed")
	ErrZFSChangeBlocked  = errors.New("ZFS pool does not support the requested change")
	ErrZFSSnapshotExists = errors.New("ZFS snapshot name is already in use")
	ErrZFSUnconfirmed    = errors.New("ZFS change could not be confirmed")
	snapshotName         = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,62}$`)
	operationID          = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

type ZFSChange struct {
	PoolGUID            string `json:"poolGuid"`
	DatasetGUID         string `json:"datasetGuid"`
	Dataset             string `json:"dataset"`
	Action              string `json:"action"`
	PreviousCompression string `json:"previousCompression,omitempty"`
	Compression         string `json:"compression,omitempty"`
	Snapshot            string `json:"snapshot,omitempty"`
}

func (c ZFSChange) Valid() bool {
	if !ValidZFSGUID(c.PoolGUID) || !ValidZFSGUID(c.DatasetGUID) ||
		!zfsDatasetName.MatchString(c.Dataset) || strings.Contains(c.Dataset, "@") {
		return false
	}
	for component := range strings.SplitSeq(c.Dataset, "/") {
		if component == "" || component == "." || component == ".." {
			return false
		}
	}
	switch c.Action {
	case "compression":
		return zfsCompression.MatchString(c.PreviousCompression) && c.PreviousCompression != c.Compression &&
			validZFSCompressionOption(c.Compression) && c.Snapshot == ""
	case "snapshot":
		return snapshotName.MatchString(c.Snapshot) && len(c.Dataset)+len(c.Snapshot)+1 <= 255 &&
			c.PreviousCompression == "" && c.Compression == ""
	default:
		return false
	}
}

func validZFSCompressionOption(option string) bool {
	return slices.Contains([]string{"on", "off", "lz4", "zstd"}, option)
}

type ZFSChangeResult struct {
	DatasetGUID  string `json:"datasetGuid"`
	Compression  string `json:"compression,omitempty"`
	Snapshot     string `json:"snapshot,omitempty"`
	SnapshotGUID string `json:"snapshotGuid,omitempty"`
}

func (r ZFSChangeResult) Matches(c ZFSChange) bool {
	if r.DatasetGUID != c.DatasetGUID {
		return false
	}
	if c.Action == "compression" {
		return r.Compression == c.Compression && r.Snapshot == "" && r.SnapshotGUID == ""
	}
	return r.Compression == "" && r.Snapshot == c.Dataset+"@"+c.Snapshot && ValidZFSGUID(r.SnapshotGUID)
}

func zfsWritableOptions(ctx context.Context, pool string) []string {
	tool, err := exec.LookPath("zpool")
	if err != nil {
		return nil
	}
	output, err := runZFSQuery(ctx, 2*time.Second, tool, "get", "-H", "-o", "property,value",
		"readonly,feature@lz4_compress,feature@zstd_compress", pool)
	if err != nil {
		return nil
	}
	properties := make(map[string]string)
	for line := range strings.SplitSeq(strings.TrimSpace(string(output)), "\n") {
		key, value, found := strings.Cut(line, "\t")
		if !found {
			return nil
		}
		properties[key] = value
	}
	if properties["readonly"] != "off" {
		return nil
	}
	options := []string{"on", "off"}
	for _, feature := range []struct{ name, algorithm string }{
		{"feature@lz4_compress", "lz4"}, {"feature@zstd_compress", "zstd"},
	} {
		if state := properties[feature.name]; state == "enabled" || state == "active" {
			options = append(options, feature.algorithm)
		}
	}
	return options
}

// ApplyZFSChange writes an operation identifier together with the OpenZFS mutation.
// The receipt lets a retry distinguish its own change from one made outside BBHyper.
func ApplyZFSChange(ctx context.Context, id string, c ZFSChange) (ZFSChangeResult, error) {
	if !c.Valid() || !operationID.MatchString(id) {
		return ZFSChangeResult{}, ErrZFSChangeBlocked
	}
	pool, err := zfsPool(ctx, c.PoolGUID)
	if err != nil {
		return ZFSChangeResult{}, err
	}
	tool, err := exec.LookPath("zfs")
	if err != nil {
		return ZFSChangeResult{}, ErrZFSUnavailable
	}
	options := zfsWritableOptions(ctx, pool.Name)
	if len(options) == 0 || (c.Action == "compression" && !slices.Contains(options, c.Compression)) {
		return ZFSChangeResult{}, ErrZFSChangeBlocked
	}
	dataset, err := readZFSTarget(ctx, tool, pool, c)
	if err != nil {
		return ZFSChangeResult{}, err
	}
	var result ZFSChangeResult
	if c.Action == "snapshot" {
		result, err = applyZFSSnapshot(ctx, tool, id, pool, c)
	} else {
		result, err = applyZFSCompression(ctx, tool, id, pool, c, dataset)
	}
	if err != nil {
		return ZFSChangeResult{}, err
	}
	current, err := zfsPool(ctx, c.PoolGUID)
	if err != nil || current.Name != pool.Name {
		return ZFSChangeResult{}, ErrZFSUnconfirmed
	}
	return result, nil
}

func readZFSTarget(ctx context.Context, tool string, pool ZFSPool, c ZFSChange) (ZFSDataset, error) {
	if c.Dataset != pool.Name && !strings.HasPrefix(c.Dataset, pool.Name+"/") {
		return ZFSDataset{}, ErrZFSDatasetChanged
	}
	output, err := runZFSQuery(ctx, 3*time.Second, tool, "list", "-Hp", "-t", "filesystem,volume", "-o", datasetColumns, c.Dataset)
	if err != nil {
		if zfsMissing(err) {
			return ZFSDataset{}, ErrZFSDatasetChanged
		}
		return ZFSDataset{}, ErrZFSUnavailable
	}
	inventory, err := parseZFSDatasets(string(output), pool)
	if err != nil || len(inventory.Datasets) != 1 {
		return ZFSDataset{}, ErrZFSUnavailable
	}
	dataset := inventory.Datasets[0]
	if dataset.Name != c.Dataset || dataset.GUID != c.DatasetGUID {
		return ZFSDataset{}, ErrZFSDatasetChanged
	}
	return dataset, nil
}

func ownZFSReceipt(ctx context.Context, tool, property, dataset, id string) (bool, error) {
	output, err := runZFSQuery(ctx, 3*time.Second, tool, "get", "-Hp", "-o", "value,source", property, dataset)
	return strings.TrimSuffix(string(output), "\n") == id+"\tlocal", err
}

func applyZFSCompression(ctx context.Context, tool, id string, pool ZFSPool, c ZFSChange, before ZFSDataset) (ZFSChangeResult, error) {
	done, err := ownZFSReceipt(ctx, tool, compressionReceipt, c.Dataset, id)
	if err != nil {
		return ZFSChangeResult{}, ErrZFSUnconfirmed
	}
	if done {
		if before.Compression != c.Compression {
			return ZFSChangeResult{}, ErrZFSDatasetChanged
		}
		return ZFSChangeResult{DatasetGUID: c.DatasetGUID, Compression: c.Compression}, nil
	}
	if before.Compression != c.PreviousCompression {
		return ZFSChangeResult{}, ErrZFSDatasetChanged
	}
	_, _ = runZFSQuery(ctx, 12*time.Second, tool, "set", "compression="+c.Compression, compressionReceipt+"="+id, c.Dataset)
	after, err := readZFSTarget(ctx, tool, pool, c)
	if err != nil || after.Compression != c.Compression {
		return ZFSChangeResult{}, ErrZFSUnconfirmed
	}
	done, err = ownZFSReceipt(ctx, tool, compressionReceipt, c.Dataset, id)
	if err != nil || !done {
		return ZFSChangeResult{}, ErrZFSUnconfirmed
	}
	return ZFSChangeResult{DatasetGUID: c.DatasetGUID, Compression: c.Compression}, nil
}

func applyZFSSnapshot(ctx context.Context, tool, id string, pool ZFSPool, c ZFSChange) (ZFSChangeResult, error) {
	name := c.Dataset + "@" + c.Snapshot
	done, err := ownZFSReceipt(ctx, tool, snapshotReceipt, name, id)
	if err == nil && !done {
		return ZFSChangeResult{}, ErrZFSSnapshotExists
	}
	if err != nil {
		if !zfsMissing(err) {
			return ZFSChangeResult{}, ErrZFSUnconfirmed
		}
		_, _ = runZFSQuery(ctx, 12*time.Second, tool, "snapshot", "-o", snapshotReceipt+"="+id, name)
		done, err = ownZFSReceipt(ctx, tool, snapshotReceipt, name, id)
		if err != nil || !done {
			return ZFSChangeResult{}, ErrZFSUnconfirmed
		}
	}
	if _, err := readZFSTarget(ctx, tool, pool, c); err != nil {
		return ZFSChangeResult{}, ErrZFSUnconfirmed
	}
	guid, err := runZFSQuery(ctx, 3*time.Second, tool, "get", "-Hp", "-o", "value", "guid", name)
	result := ZFSChangeResult{DatasetGUID: c.DatasetGUID, Snapshot: name, SnapshotGUID: strings.TrimSpace(string(guid))}
	if err != nil || !result.Matches(c) {
		return ZFSChangeResult{}, ErrZFSUnconfirmed
	}
	return result, nil
}

func zfsMissing(err error) bool {
	var failure *exec.ExitError
	return errors.As(err, &failure) && strings.Contains(string(failure.Stderr), "dataset does not exist")
}
