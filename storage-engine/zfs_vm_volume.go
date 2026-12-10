package storage

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	vmVolumeOwner     = "org.bbhyper:vm-disk"
	vmVolumeRestore   = "org.bbhyper:vm-restore"
	vmVolumeBlockSize = 16 << 10
)

var (
	ErrVMVolumeNotFound   = errors.New("VM system volume not found")
	ErrVMVolumeChanged    = errors.New("VM system volume has a different identity or configuration")
	ErrVMVolumeCapacity   = errors.New("OpenZFS cannot reserve the requested capacity")
	ErrVMVolumeDependents = errors.New("the VM volume has snapshots or dependent clones")
)

// VMVolumeRef survives a pool rename and identifies the original volume if a name is reused.
type VMVolumeRef struct {
	PoolGUID   string `json:"poolGuid"`
	VolumeGUID string `json:"volumeGuid"`
}

func (r VMVolumeRef) Valid() bool {
	return ValidZFSGUID(r.PoolGUID) && ValidZFSGUID(r.VolumeGUID)
}

func ValidVMVolumeDataset(dataset, vmID string) bool {
	pool, volume, found := strings.Cut(dataset, "/")
	return found && operationID.MatchString(vmID) && zfsPoolName.MatchString(pool) &&
		zfsDatasetName.MatchString(dataset) && volume == "bbhyper-vm-"+vmID
}

type VMVolume struct {
	Ref             VMVolumeRef
	Dataset         string
	SizeBytes       uint64
	AllocatedBytes  uint64
	ReadOnly        bool
	RestoreIdentity string
}

type vmVolumeTarget struct {
	pool ZFSPool
	tool string
	name string
	vmID string
}

func findVMVolumeTarget(ctx context.Context, poolGUID, vmID string) (vmVolumeTarget, error) {
	if !ValidZFSGUID(poolGUID) || !operationID.MatchString(vmID) {
		return vmVolumeTarget{}, ErrZFSChangeBlocked
	}
	pool, err := zfsPool(ctx, poolGUID)
	if err != nil {
		return vmVolumeTarget{}, err
	}
	name := pool.Name + "/bbhyper-vm-" + vmID
	if !ValidVMVolumeDataset(name, vmID) {
		return vmVolumeTarget{}, ErrZFSChangeBlocked
	}
	tool, err := exec.LookPath("zfs")
	if err != nil {
		return vmVolumeTarget{}, ErrZFSUnavailable
	}
	return vmVolumeTarget{pool: pool, tool: tool, name: name, vmID: vmID}, nil
}

// CheckVMVolumeDeletion performs an OpenZFS dry run before the caller retires
// the VM definition. The real destroy command still checks for dependents.
func CheckVMVolumeDeletion(ctx context.Context, vmID string, ref VMVolumeRef, bytes uint64) error {
	if !ref.Valid() {
		return ErrVMVolumeChanged
	}
	target, err := findVMVolumeTarget(ctx, ref.PoolGUID, vmID)
	if err != nil {
		return err
	}
	volume, err := target.read(ctx, ref.VolumeGUID)
	if err != nil {
		return err
	}
	if volume.ReadOnly || volume.SizeBytes != bytes || len(zfsWritableOptions(ctx, target.pool.Name)) == 0 {
		return ErrZFSChangeBlocked
	}
	_, err = runZFSQuery(ctx, 10*time.Second, target.tool, "destroy", "-n", target.name)
	if err != nil {
		var failure *exec.ExitError
		if errors.As(err, &failure) {
			diagnosis := string(failure.Stderr)
			if strings.Contains(diagnosis, "has children") || strings.Contains(diagnosis, "has dependent clones") {
				return ErrVMVolumeDependents
			}
		}
		return ErrZFSUnconfirmed
	}
	return target.checkPool(ctx)
}

func (target vmVolumeTarget) checkPool(ctx context.Context) error {
	pool, err := zfsPool(ctx, target.pool.GUID)
	if err != nil || pool.Name != target.pool.Name {
		return ErrZFSUnconfirmed
	}
	return nil
}

func (target vmVolumeTarget) read(ctx context.Context, expectedGUID string) (VMVolume, error) {
	output, err := runZFSQuery(ctx, 3*time.Second, target.tool, "get", "-Hp", "-o", "property,value,source",
		"guid,type,volsize,volblocksize,volmode,readonly,usedbydataset,"+vmVolumeOwner+","+vmVolumeRestore, target.name)
	if poolErr := target.checkPool(ctx); poolErr != nil {
		return VMVolume{}, poolErr
	}
	if err != nil {
		if zfsMissing(err) {
			return VMVolume{}, ErrVMVolumeNotFound
		}
		return VMVolume{}, ErrZFSUnavailable
	}
	return target.parse(string(output), expectedGUID)
}

func (target vmVolumeTarget) parse(output, expectedGUID string) (VMVolume, error) {
	type property struct{ value, source string }
	props := make(map[string]property, 8)
	for line := range strings.SplitSeq(strings.TrimSuffix(output, "\n"), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			return VMVolume{}, ErrZFSUnavailable
		}
		if _, exists := props[fields[0]]; exists {
			return VMVolume{}, ErrZFSUnavailable
		}
		props[fields[0]] = property{fields[1], fields[2]}
	}
	guid := props["guid"].value
	if props["type"].value != "volume" || props[vmVolumeOwner] != (property{target.vmID, "local"}) ||
		!ValidZFSGUID(guid) || (expectedGUID != "" && guid != expectedGUID) ||
		props["volmode"].value != "dev" || props["volblocksize"].value != strconv.Itoa(vmVolumeBlockSize) {
		return VMVolume{}, ErrVMVolumeChanged
	}
	size, sizeErr := strconv.ParseUint(props["volsize"].value, 10, 64)
	allocated, allocationErr := strconv.ParseUint(props["usedbydataset"].value, 10, 64)
	readOnly := props["readonly"].value
	if sizeErr != nil || !ValidVMVolumeSize(size) || allocationErr != nil || (readOnly != "on" && readOnly != "off") {
		return VMVolume{}, ErrZFSUnavailable
	}
	restore := props[vmVolumeRestore]
	var identity string
	if restore.source == "local" {
		if !validVMRestoreIdentity(restore.value) {
			return VMVolume{}, ErrVMVolumeChanged
		}
		identity = restore.value
	}
	return VMVolume{
		Ref: VMVolumeRef{PoolGUID: target.pool.GUID, VolumeGUID: guid}, Dataset: target.name,
		SizeBytes: size, AllocatedBytes: allocated, ReadOnly: readOnly == "on", RestoreIdentity: identity,
	}, nil
}

func ValidVMVolumeSize(bytes uint64) bool {
	return bytes != 0 && bytes%vmVolumeBlockSize == 0
}

// ReadVMVolume verifies the locally assigned owner and the persisted pool and volume GUIDs.
func ReadVMVolume(ctx context.Context, vmID string, ref VMVolumeRef) (VMVolume, error) {
	if !ref.Valid() {
		return VMVolume{}, ErrVMVolumeChanged
	}
	target, err := findVMVolumeTarget(ctx, ref.PoolGUID, vmID)
	if err != nil {
		return VMVolume{}, err
	}
	return target.read(ctx, ref.VolumeGUID)
}

// CreateVMVolume provisions reserved capacity. A retry can recover a volume with
// the same owner and size when the native create succeeded before its reply arrived.
// The caller holds the VM definition lock and only calls this before recording a volume.
func CreateVMVolume(ctx context.Context, vmID, poolGUID string, bytes uint64) (VMVolume, error) {
	return createVMVolume(ctx, vmID, poolGUID, bytes, nil, "")
}

func CreateVMVolumeForPolicy(ctx context.Context, vmID, poolGUID string, bytes uint64, constraints VMStorageConstraints) (VMVolume, error) {
	if !constraints.Valid() {
		return VMVolume{}, ErrZFSChangeBlocked
	}
	return createVMVolume(ctx, vmID, poolGUID, bytes, &constraints, "")
}

// CreateVMRestoreVolume claims a volume for one exact restore request before any
// disk bytes can be written. A retry can recover only its own volume.
func CreateVMRestoreVolume(ctx context.Context, vmID, poolGUID string, bytes uint64, identity string) (VMVolume, error) {
	if !validVMRestoreIdentity(identity) {
		return VMVolume{}, ErrZFSChangeBlocked
	}
	return createVMVolume(ctx, vmID, poolGUID, bytes, nil, identity)
}

// CreateMixedMoveVolume reserves one volume for the verified move request.
func CreateMixedMoveVolume(ctx context.Context, vmID, poolGUID string, bytes uint64, identity string, constraints VMStorageConstraints) (VMVolume, error) {
	if !validVMRestoreIdentity(identity) || !constraints.Valid() {
		return VMVolume{}, ErrZFSChangeBlocked
	}
	return createVMVolume(ctx, vmID, poolGUID, bytes, &constraints, identity)
}

// ReadMixedMoveVolume recognizes an uncommitted volume even if the worker
// stopped between OpenZFS creating it and the job recording its GUID.
func ReadMixedMoveVolume(ctx context.Context, vmID, poolGUID, identity string) (VMVolume, error) {
	if !validVMRestoreIdentity(identity) {
		return VMVolume{}, ErrVMVolumeChanged
	}
	target, err := findVMVolumeTarget(ctx, poolGUID, vmID)
	if err != nil {
		return VMVolume{}, err
	}
	volume, err := target.read(ctx, "")
	if err != nil {
		return VMVolume{}, err
	}
	if volume.RestoreIdentity != identity || volume.ReadOnly {
		return VMVolume{}, ErrVMVolumeChanged
	}
	return volume, nil
}

func validVMRestoreIdentity(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func createVMVolume(ctx context.Context, vmID, poolGUID string, bytes uint64, constraints *VMStorageConstraints, restore string) (VMVolume, error) {
	if !ValidVMVolumeSize(bytes) {
		return VMVolume{}, ErrZFSChangeBlocked
	}
	target, err := findVMVolumeTarget(ctx, poolGUID, vmID)
	if err != nil {
		return VMVolume{}, err
	}
	return target.create(ctx, bytes, constraints, restore)
}

func (target vmVolumeTarget) create(ctx context.Context, bytes uint64, constraints *VMStorageConstraints, restore string) (VMVolume, error) {
	created := false
	volume, err := target.read(ctx, "")
	if errors.Is(err, ErrVMVolumeNotFound) {
		space, writable := zfsVMVolumeSpace(ctx, []string{target.pool.Name})[target.pool.Name]
		if target.pool.Health != "ONLINE" || !writable {
			return VMVolume{}, ErrZFSChangeBlocked
		}
		if space.available < bytes {
			return VMVolume{}, ErrVMVolumeCapacity
		}
		if constraints != nil {
			if err := target.checkStoragePolicy(ctx, *constraints, space.available, bytes); err != nil {
				return VMVolume{}, err
			}
		}
		if err := target.checkPool(ctx); err != nil {
			return VMVolume{}, err
		}
		args := []string{"create", "-b", strconv.Itoa(vmVolumeBlockSize), "-o", "volmode=dev", "-o", vmVolumeOwner + "=" + target.vmID}
		if restore != "" {
			args = append(args, "-o", vmVolumeRestore+"="+restore)
		}
		args = append(args, "-V", strconv.FormatUint(bytes, 10), target.name)
		_, createErr := runZFSQuery(ctx, 30*time.Second, target.tool, args...)
		created = createErr == nil
		volume, err = target.read(ctx, "")
		if errors.Is(err, ErrVMVolumeNotFound) && createErr != nil {
			var failure *exec.ExitError
			if errors.As(createErr, &failure) && strings.Contains(string(failure.Stderr), "out of space") {
				return VMVolume{}, ErrVMVolumeCapacity
			}
			return VMVolume{}, ErrZFSUnconfirmed
		}
	}
	if err != nil {
		return VMVolume{}, err
	}
	if volume.SizeBytes != bytes || volume.ReadOnly || volume.RestoreIdentity != restore {
		return VMVolume{}, ErrVMVolumeChanged
	}
	if constraints != nil {
		space, writable := zfsVMVolumeSpace(ctx, []string{target.pool.Name})[target.pool.Name]
		if !writable {
			return VMVolume{}, ErrZFSChangeBlocked
		}
		if err := target.checkStoragePolicy(ctx, *constraints, space.available, 0); err != nil {
			// A volume from a previous attempt may already contain VM data.
			if created && (errors.Is(err, ErrVMVolumeCapacity) || errors.Is(err, ErrVMStoragePolicyMismatch)) {
				if cleanup := target.destroy(ctx, volume.Ref.VolumeGUID); cleanup != nil {
					return VMVolume{}, cleanup
				}
			}
			return VMVolume{}, err
		}
	}
	return volume, nil
}

var ErrVMStoragePolicyMismatch = errors.New("the ZFS pool does not meet the VM storage policy")

func (target vmVolumeTarget) checkStoragePolicy(ctx context.Context, constraints VMStorageConstraints, available, allocation uint64) error {
	pool := target.pool
	pool.VMVolumeAvailableBytes = &available
	if constraints.VdevFailures != 0 || constraints.Media == VMStorageSolidState {
		pool.VMPlacement = observeZFSVMPlacement(ctx, []string{pool.Name})[pool.Name]
	}
	if err := target.checkPool(ctx); err != nil {
		return err
	}
	switch constraints.CheckPool(pool, allocation) {
	case "":
		return nil
	case VMStorageCapacity:
		return ErrVMVolumeCapacity
	case VMStoragePolicyMismatch:
		return ErrVMStoragePolicyMismatch
	default:
		return ErrZFSChangeBlocked
	}
}

// GrowVMVolume accepts either the expected starting size or an already completed
// grow to the same target. The caller serializes changes to this VM's system disk.
func GrowVMVolume(ctx context.Context, vmID string, ref VMVolumeRef, from, to uint64) (VMVolume, error) {
	return growVMVolume(ctx, vmID, ref, from, to, nil)
}

func GrowVMVolumeForPolicy(ctx context.Context, vmID string, ref VMVolumeRef, from, to uint64, constraints VMStorageConstraints) (VMVolume, error) {
	if !constraints.Valid() {
		return VMVolume{}, ErrZFSChangeBlocked
	}
	return growVMVolume(ctx, vmID, ref, from, to, &constraints)
}

func growVMVolume(ctx context.Context, vmID string, ref VMVolumeRef, from, to uint64, constraints *VMStorageConstraints) (VMVolume, error) {
	if !ref.Valid() || !ValidVMVolumeSize(from) || !ValidVMVolumeSize(to) || to <= from {
		return VMVolume{}, ErrZFSChangeBlocked
	}
	target, err := findVMVolumeTarget(ctx, ref.PoolGUID, vmID)
	if err != nil {
		return VMVolume{}, err
	}
	volume, err := target.read(ctx, ref.VolumeGUID)
	if err != nil {
		return VMVolume{}, err
	}
	if volume.ReadOnly || (volume.SizeBytes != from && volume.SizeBytes != to) {
		return VMVolume{}, ErrVMVolumeChanged
	}
	if volume.SizeBytes == to {
		return volume, nil
	}
	if constraints != nil {
		if err := target.reservePolicyGrowth(ctx, volume, to, *constraints); err != nil {
			return VMVolume{}, err
		}
	}
	_, _ = runZFSQuery(ctx, 30*time.Second, target.tool, "set", "volsize="+strconv.FormatUint(to, 10), target.name)
	volume, err = target.read(ctx, ref.VolumeGUID)
	if err != nil || volume.SizeBytes != to {
		return VMVolume{}, ErrZFSUnconfirmed
	}
	return volume, nil
}

// DestroyVMVolume removes only the named volume. OpenZFS refuses the operation
// while snapshots or clones depend on it. The caller holds the VM definition lock.
func DestroyVMVolume(ctx context.Context, vmID string, ref VMVolumeRef) error {
	if !ref.Valid() {
		return ErrVMVolumeChanged
	}
	target, err := findVMVolumeTarget(ctx, ref.PoolGUID, vmID)
	if err != nil {
		return err
	}
	return target.destroy(ctx, ref.VolumeGUID)
}

func (target vmVolumeTarget) destroy(ctx context.Context, guid string) error {
	const attempts = 11
	for attempt := 1; ; attempt++ {
		volume, err := target.read(ctx, guid)
		if errors.Is(err, ErrVMVolumeNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if volume.ReadOnly {
			return ErrZFSChangeBlocked
		}
		_, destroyErr := runZFSQuery(ctx, 30*time.Second, target.tool, "destroy", target.name)
		_, confirmationErr := target.read(ctx, guid)
		if errors.Is(confirmationErr, ErrVMVolumeNotFound) {
			return nil
		}
		var failure *exec.ExitError
		if !errors.As(destroyErr, &failure) {
			return errors.Join(ErrZFSUnconfirmed, destroyErr, confirmationErr)
		}
		diagnosis := strings.TrimSpace(string(failure.Stderr))
		if confirmationErr != nil || attempt == attempts || !strings.Contains(diagnosis, "dataset is busy") {
			return errors.Join(fmt.Errorf("%w: %s", ErrZFSUnconfirmed, diagnosis), confirmationErr)
		}
		// A block-device probe can briefly keep the exact zvol open. Check its
		// pool and volume identity again before retrying the non-forced destroy.
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.Join(ErrZFSUnconfirmed, ctx.Err())
		case <-timer.C:
		}
	}
}
