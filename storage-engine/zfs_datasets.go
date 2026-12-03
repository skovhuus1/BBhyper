package storage

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type ZFSDataset struct {
	Name            string  `json:"name"`
	GUID            string  `json:"guid"`
	Type            string  `json:"type"`
	Compression     string  `json:"compression,omitempty"`
	UsedBytes       *uint64 `json:"usedBytes,omitempty"`
	AvailableBytes  *uint64 `json:"availableBytes,omitempty"`
	ReferencedBytes *uint64 `json:"referencedBytes,omitempty"`
	VolumeBytes     *uint64 `json:"volumeBytes,omitempty"`
}

type ZFSDatasetInventory struct {
	Pool               string       `json:"pool"`
	PoolGUID           string       `json:"poolGuid"`
	Datasets           []ZFSDataset `json:"datasets"`
	CompressionOptions []string     `json:"compressionOptions,omitempty"`
}

var (
	ErrZFSPoolNotFound = errors.New("OpenZFS pool not found")
	ErrZFSUnavailable  = errors.New("OpenZFS datasets unavailable")
	zfsDatasetName     = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9 ._:%/@-]{0,254}$`)
	zfsCompression     = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
)

func (i ZFSDatasetInventory) Valid(poolGUID string) bool {
	if !ValidZFSGUID(poolGUID) || i.PoolGUID != poolGUID || !zfsPoolName.MatchString(i.Pool) || i.Datasets == nil {
		return false
	}
	for index, option := range i.CompressionOptions {
		if !validZFSCompressionOption(option) || slices.Contains(i.CompressionOptions[:index], option) {
			return false
		}
	}
	names := make(map[string]bool, len(i.Datasets))
	for _, d := range i.Datasets {
		matchesPool := d.Name == i.Pool || strings.HasPrefix(d.Name, i.Pool+"/") || strings.HasPrefix(d.Name, i.Pool+"@")
		if !matchesPool || !zfsDatasetName.MatchString(d.Name) || !ValidZFSGUID(d.GUID) || names[d.Name] ||
			(d.Compression != "" && !zfsCompression.MatchString(d.Compression)) {
			return false
		}
		parent, snapshot, found := strings.Cut(d.Name, "@")
		for component := range strings.SplitSeq(parent, "/") {
			if component == "" || component == "." || component == ".." {
				return false
			}
		}
		switch d.Type {
		case "filesystem", "volume":
			if found {
				return false
			}
		case "snapshot":
			if !found || snapshot == "" || strings.ContainsAny(snapshot, "@/") {
				return false
			}
		default:
			return false
		}
		names[d.Name] = true
	}
	return true
}

// ReadZFSDatasets resolves a locally imported pool by GUID before and after the query.
func ReadZFSDatasets(ctx context.Context, poolGUID string) (ZFSDatasetInventory, error) {
	if !ValidZFSGUID(poolGUID) {
		return ZFSDatasetInventory{}, ErrZFSPoolNotFound
	}
	pool, err := zfsPool(ctx, poolGUID)
	if err != nil {
		return ZFSDatasetInventory{}, err
	}
	zfs, err := exec.LookPath("zfs")
	if err != nil {
		return ZFSDatasetInventory{}, ErrZFSUnavailable
	}
	output, err := runZFSQuery(ctx, 6*time.Second, zfs, "list", "-Hpr", "-t", "filesystem,volume,snapshot", "-o", datasetColumns, pool.Name)
	if err != nil {
		return ZFSDatasetInventory{}, ErrZFSUnavailable
	}
	result, err := parseZFSDatasets(string(output), pool)
	if err != nil {
		return ZFSDatasetInventory{}, err
	}
	result.CompressionOptions = zfsWritableOptions(ctx, pool.Name)
	current, err := zfsPool(ctx, poolGUID)
	if err != nil || current.Name != pool.Name {
		return ZFSDatasetInventory{}, ErrZFSUnavailable
	}
	return result, nil
}

func zfsPool(ctx context.Context, guid string) (ZFSPool, error) {
	inventory := ObserveZFS(ctx)
	if inventory.State != "available" || !inventory.Datasets {
		return ZFSPool{}, ErrZFSUnavailable
	}
	for _, pool := range inventory.Pools {
		if pool.GUID == guid {
			return pool, nil
		}
	}
	return ZFSPool{}, ErrZFSPoolNotFound
}

func parseZFSDatasets(output string, pool ZFSPool) (ZFSDatasetInventory, error) {
	result := ZFSDatasetInventory{Pool: pool.Name, PoolGUID: pool.GUID, Datasets: []ZFSDataset{}}
	if output != "" {
		for line := range strings.SplitSeq(strings.TrimSuffix(output, "\n"), "\n") {
			data := strings.Split(line, "\t")
			if len(data) != 8 {
				return ZFSDatasetInventory{}, ErrZFSUnavailable
			}
			dataset := ZFSDataset{Name: data[0], GUID: data[1], Type: data[2], Compression: data[3]}
			if dataset.Compression == "-" {
				dataset.Compression = ""
			}
			var sizes [4]*uint64
			for index, raw := range data[4:] {
				if raw == "-" {
					continue
				}
				value, err := strconv.ParseUint(raw, 10, 64)
				if err != nil {
					return ZFSDatasetInventory{}, ErrZFSUnavailable
				}
				sizes[index] = &value
			}
			dataset.UsedBytes, dataset.AvailableBytes, dataset.ReferencedBytes, dataset.VolumeBytes = sizes[0], sizes[1], sizes[2], sizes[3]
			result.Datasets = append(result.Datasets, dataset)
		}
	}
	if !result.Valid(pool.GUID) {
		return ZFSDatasetInventory{}, ErrZFSUnavailable
	}
	return result, nil
}
