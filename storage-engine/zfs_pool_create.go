package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"
)

const (
	zfsCacheFile       = "/etc/zfs/zpool.cache"
	zfsCreateProperty  = "org.bbhyper:pool-create"
	minZFSPoolDiskSize = 128 << 20
	maxZFSPoolDisks    = 16
)

var (
	ErrZFSPoolCreateUnsupported = errors.New("ZFS pool creation is unavailable")
	ErrZFSPoolNameInUse         = errors.New("the ZFS pool name is already in use")
	ErrZFSPoolDiskChanged       = errors.New("a selected disk is no longer eligible")
	ErrZFSPoolCreateUnconfirmed = errors.New("ZFS pool creation could not be confirmed")
	zfsNewPoolName              = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9._:-]{0,62}$`)
	zfsDeviceLink               = regexp.MustCompile(`^/dev/disk/by-id/[A-Za-z0-9._:+-]{1,240}$`)
	zfsKernelDevice             = regexp.MustCompile(`^/dev/[A-Za-z][A-Za-z0-9._-]{0,63}$`)
	zfsDiskDigest               = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type ZFSPoolDiskRef struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
}

type ZFSPoolDisk struct {
	ZFSPoolDiskRef
	Device     string `json:"device"`
	ByID       string `json:"byId,omitempty"`
	Model      string `json:"model,omitempty"`
	Serial     string `json:"serial,omitempty"`
	SizeBytes  uint64 `json:"sizeBytes"`
	Blocked    string `json:"blocked,omitempty"`
	majorMinor string
	sequence   string
}

type ZFSPoolCandidates struct {
	Disks []ZFSPoolDisk `json:"disks"`
}

func (c ZFSPoolCandidates) Valid() bool {
	return c.valid(true)
}

func (c ZFSPoolCandidates) valid(requireByID bool) bool {
	if c.Disks == nil {
		return false
	}
	seen := make(map[string]bool, len(c.Disks))
	for _, disk := range c.Disks {
		if !disk.ZFSPoolDiskRef.valid() || seen[disk.ID] || !zfsKernelDevice.MatchString(disk.Device) ||
			(disk.ByID != "" && !zfsDeviceLink.MatchString(disk.ByID)) ||
			!safeZFSDiskLabel(disk.Model) || !safeZFSDiskLabel(disk.Serial) {
			return false
		}
		switch disk.Blocked {
		case "":
			if (requireByID && disk.ByID == "") || disk.SizeBytes < minZFSPoolDiskSize {
				return false
			}
		case "unstable", "nonlocal", "readonly", "removable", "too_small", "in_use", "signature", "unavailable", "identity_conflict":
		default:
			return false
		}
		seen[disk.ID] = true
	}
	return true
}

func safeZFSDiskLabel(value string) bool {
	return len(value) <= 256 && !strings.ContainsFunc(value, unicode.IsControl)
}

func (d ZFSPoolDiskRef) valid() bool {
	return zfsDiskDigest.MatchString(d.ID) && zfsDiskDigest.MatchString(d.Revision)
}

type ZFSPoolCreatePlan struct {
	Name   string           `json:"name"`
	Layout string           `json:"layout"`
	Disks  []ZFSPoolDiskRef `json:"disks"`
}

func (p ZFSPoolCreatePlan) Valid() bool {
	if !zfsNewPoolName.MatchString(p.Name) || len(p.Disks) > maxZFSPoolDisks {
		return false
	}
	name := strings.ToLower(p.Name)
	if name == "log" || strings.HasPrefix(name, "mirror") || strings.HasPrefix(name, "raidz") ||
		strings.HasPrefix(name, "draid") || strings.HasPrefix(name, "spare") {
		return false
	}
	minimum := 0
	switch p.Layout {
	case "single":
		if len(p.Disks) != 1 {
			return false
		}
		minimum = 1
	case "mirror":
		minimum = 2
	case "raidz1":
		minimum = 3
	case "raidz2":
		minimum = 4
	case "raidz3":
		minimum = 5
	default:
		return false
	}
	if len(p.Disks) < minimum {
		return false
	}
	seen := make(map[string]bool, len(p.Disks))
	for _, disk := range p.Disks {
		if !disk.valid() || seen[disk.ID] {
			return false
		}
		seen[disk.ID] = true
	}
	return true
}

func (p ZFSPoolCreatePlan) Revision() string {
	data, _ := json.Marshal(p)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

type ZFSPoolCreated struct {
	Pool        string `json:"pool"`
	PoolGUID    string `json:"poolGuid"`
	Layout      string `json:"layout"`
	MemberCount int    `json:"memberCount"`
}

func (r ZFSPoolCreated) Matches(plan ZFSPoolCreatePlan) bool {
	return ValidZFSGUID(r.PoolGUID) && plan.Name == r.Pool && plan.Layout == r.Layout && len(plan.Disks) == r.MemberCount
}

func zfsPoolCreateTools() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	for _, name := range []string{"lsblk", "wipefs", "zdb"} {
		if _, err := exec.LookPath(name); err != nil {
			return false
		}
	}
	dir, err := os.Stat("/etc/zfs")
	return err == nil && dir.IsDir()
}

func ReadZFSPoolCandidates(ctx context.Context) (ZFSPoolCandidates, error) {
	if inventory := ObserveZFS(ctx); !inventory.PoolCreation {
		return ZFSPoolCandidates{}, ErrZFSPoolCreateUnsupported
	}
	return readZFSPoolDisks(ctx, nil)
}

func CreateZFSPool(ctx context.Context, id string, plan ZFSPoolCreatePlan) (ZFSPoolCreated, error) {
	if !operationID.MatchString(id) || !plan.Valid() {
		return ZFSPoolCreated{}, ErrZFSPoolDiskChanged
	}
	inventory := ObserveZFS(ctx)
	if !inventory.PoolCreation {
		return ZFSPoolCreated{}, ErrZFSPoolCreateUnsupported
	}
	receipt := id + ":" + plan.Revision()
	if result, exists, err := findZFSPoolCreated(ctx, inventory, plan, receipt, zfsCacheFile); exists || err != nil {
		return result, err
	}
	selected := make(map[string]bool, len(plan.Disks))
	for _, disk := range plan.Disks {
		selected[disk.ID] = true
	}
	current, err := readZFSPoolDisks(ctx, selected)
	if err != nil {
		return ZFSPoolCreated{}, ErrZFSUnavailable
	}
	paths, err := resolveZFSPoolDisks(plan, current)
	if err != nil {
		return ZFSPoolCreated{}, err
	}
	return createZFSPool(ctx, plan, receipt, zfsCacheFile, paths)
}

func resolveZFSPoolDisks(plan ZFSPoolCreatePlan, current ZFSPoolCandidates) ([]string, error) {
	disks := make(map[string]ZFSPoolDisk, len(current.Disks))
	for _, disk := range current.Disks {
		disks[disk.ID] = disk
	}
	paths := make([]string, 0, len(plan.Disks))
	for _, selected := range plan.Disks {
		disk, present := disks[selected.ID]
		if !present || disk.ZFSPoolDiskRef != selected || disk.Blocked != "" || !zfsDeviceLink.MatchString(disk.ByID) {
			return nil, ErrZFSPoolDiskChanged
		}
		paths = append(paths, disk.ByID)
	}
	return paths, nil
}

func createZFSPool(ctx context.Context, plan ZFSPoolCreatePlan, receipt, cache string, paths []string) (ZFSPoolCreated, error) {
	tool, err := exec.LookPath("zpool")
	if err != nil {
		return ZFSPoolCreated{}, ErrZFSPoolCreateUnsupported
	}
	args := []string{"create", "-m", "none", "-o", "cachefile=" + cache, "-O", zfsCreateProperty + "=" + receipt, plan.Name}
	if plan.Layout != "single" {
		args = append(args, plan.Layout)
	}
	// OpenZFS performs its own in-use checks again. The create command uses
	// resolved stable links and leaves OpenZFS's force option disabled.
	_, _ = runZFSQuery(ctx, 22*time.Second, tool, append(args, paths...)...)
	result, exists, err := findZFSPoolCreated(ctx, ObserveZFS(ctx), plan, receipt, cache)
	if !exists || err != nil {
		return ZFSPoolCreated{}, ErrZFSPoolCreateUnconfirmed
	}
	return result, nil
}

func findZFSPoolCreated(ctx context.Context, inventory ZFSInventory, plan ZFSPoolCreatePlan, receipt, cache string) (ZFSPoolCreated, bool, error) {
	if inventory.State != "available" || !inventory.Datasets {
		return ZFSPoolCreated{}, false, ErrZFSPoolCreateUnconfirmed
	}
	for _, pool := range inventory.Pools {
		if pool.Name != plan.Name {
			continue
		}
		zfs, err := exec.LookPath("zfs")
		if err != nil {
			return ZFSPoolCreated{}, true, ErrZFSPoolCreateUnconfirmed
		}
		owned, err := ownZFSReceipt(ctx, zfs, zfsCreateProperty, pool.Name, receipt)
		if err != nil {
			return ZFSPoolCreated{}, true, ErrZFSPoolCreateUnconfirmed
		}
		if !owned {
			return ZFSPoolCreated{}, true, ErrZFSPoolNameInUse
		}
		cacheFile, err := os.Stat(cache)
		if err != nil || !cacheFile.Mode().IsRegular() || cacheFile.Size() == 0 || !ValidZFSGUID(pool.GUID) {
			return ZFSPoolCreated{}, true, ErrZFSPoolCreateUnconfirmed
		}
		tool, err := exec.LookPath("zpool")
		if err != nil {
			return ZFSPoolCreated{}, true, ErrZFSPoolCreateUnconfirmed
		}
		property, err := runZFSQuery(ctx, 3*time.Second, tool, "get", "-H", "-o", "value", "cachefile", pool.Name)
		if err != nil || strings.TrimSpace(string(property)) != cache || !zfsCacheHasPool(ctx, cache, pool) {
			return ZFSPoolCreated{}, true, ErrZFSPoolCreateUnconfirmed
		}
		return ZFSPoolCreated{Pool: pool.Name, PoolGUID: pool.GUID, Layout: plan.Layout, MemberCount: len(plan.Disks)}, true, nil
	}
	return ZFSPoolCreated{}, false, nil
}

func zfsCacheHasPool(ctx context.Context, cache string, pool ZFSPool) bool {
	zdb, err := exec.LookPath("zdb")
	if err != nil {
		return false
	}
	// With no pool argument zdb dumps only the configuration cache.
	output, err := runZFSQuery(ctx, 3*time.Second, zdb, "-C", "-U", cache)
	return err == nil && zfsCacheEntry(string(output), pool)
}

func zfsCacheEntry(output string, pool ZFSPool) bool {
	inPool := false
	for line := range strings.SplitSeq(output, "\n") {
		switch {
		case line == pool.Name+":":
			inPool = true
		case line != "" && line[0] != ' ' && line[0] != '\t':
			inPool = false
		case inPool && line == "    pool_guid: "+pool.GUID:
			return true
		}
	}
	return false
}
