package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
)

const (
	bootUpdateDirectory   = "/var/lib/bbhyper/update-transactions"
	bootUpdateRequest     = "var/lib/bbhyper/update-transactions/.boot-update.json"
	bootUpdateTrust       = "etc/bbhyper/update-keys"
	bootUpdateTriggerPath = "system-update"
	bootUpdateUnit        = "bbh-system-update.service"
)

const bootUpdateUnitBody = `[Unit]
Description=Install a BBHyper update before normal boot
DefaultDependencies=no
Requires=sysinit.target
After=sysinit.target system-update-pre.target
Before=system-update.target shutdown.target
Conflicts=shutdown.target
RefuseManualStart=yes
ConditionPathIsSymbolicLink=/system-update

[Service]
Type=oneshot
ExecStart=/usr/lib/bbhyper/bbhyper-release apply-system-update
TimeoutStartSec=40min
PrivateNetwork=yes
UMask=0077
`

type BootNodeUpdate struct {
	PlanID        string `json:"planId"`
	Channel       string `json:"channel"`
	Version       string `json:"version"`
	State         string `json:"state"`
	ScheduledBoot string `json:"scheduledBoot"`
	ReplaceConfig bool   `json:"replaceConfig"`
	Error         string `json:"error,omitempty"`
}

// BootNodeUpdateStatus returns the last update request and its current status.
func BootNodeUpdateStatus() (*BootNodeUpdate, error) {
	system, unlock, err := lockBootUpdateRoot()
	if err != nil {
		return nil, err
	}
	defer unlock()
	request, err := readBootUpdate(system)
	if err != nil || request == nil || request.State != "scheduled" {
		return request, err
	}
	owned, _, err := bootUpdateTrigger(system)
	if err != nil || owned {
		return request, err
	}
	marker, err := pendingOfflinePlan(system)
	if err != nil {
		return nil, err
	}
	if marker == request.PlanID {
		request.State = "recovery_required"
		return request, nil
	}
	receipt, err := readNodeInstallReceipt(system)
	if err != nil {
		return nil, err
	}
	request.State = "not_scheduled"
	if receipt != nil && receipt.PlanID == request.PlanID && receipt.Version == request.Version {
		request.State = "installed"
	}
	return request, nil
}

// CancelBootNodeUpdate releases the boot reservation for the selected plan.
func CancelBootNodeUpdate(planID string) (BootNodeUpdate, error) {
	if !ValidID(planID) {
		return BootNodeUpdate{}, errors.New("provide the approved node plan ID")
	}
	system, unlock, err := lockBootUpdateRoot()
	if err != nil {
		return BootNodeUpdate{}, err
	}
	defer unlock()
	request, err := readBootUpdate(system)
	if err != nil {
		return BootNodeUpdate{}, err
	}
	if request == nil || request.PlanID != planID || (request.State != "scheduled" && request.State != "canceled") {
		return BootNodeUpdate{}, errors.New("the approved plan has no scheduled boot update")
	}
	owned, exists, err := bootUpdateTrigger(system)
	if err != nil {
		return BootNodeUpdate{}, err
	}
	if request.State == "canceled" && !owned {
		return *request, nil
	}
	if !owned {
		if exists {
			return BootNodeUpdate{}, errors.New("the offline boot is reserved by another updater")
		}
		return BootNodeUpdate{}, errors.New("the selected update has no active boot reservation")
	}
	if marker, err := pendingOfflinePlan(system); err != nil || marker != "" {
		return BootNodeUpdate{}, errors.Join(err, errors.New("resolve the interrupted installation before canceling"))
	}
	if err := removeBootUpdateTrigger(system); err != nil {
		return BootNodeUpdate{}, err
	}
	request.State = "canceled"
	return *request, saveBootUpdate(system, *request)
}

func lockBootUpdateRoot() (*os.Root, func(), error) {
	if os.Geteuid() != 0 {
		return nil, nil, errors.New("boot updates require root on a BBHyper node")
	}
	system, err := os.OpenRoot("/")
	if err != nil {
		return nil, nil, err
	}
	lock, err := lockNodeRoot(system, false)
	if err != nil {
		system.Close()
		return nil, nil, err
	}
	return system, func() { lock.Close(); system.Close() }, nil
}

func readBootUpdate(system *os.Root) (*BootNodeUpdate, error) {
	if err := validateNodeParent(system, bootUpdateRequest, false, false); err != nil {
		return nil, err
	}
	info, err := system.Lstat(bootUpdateRequest)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	uid, gid := nodeOwner(info)
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || uid != 0 || gid != 0 {
		return nil, errors.New("boot update request is not a private root file")
	}
	data, err := readMetadata(system, bootUpdateRequest, 8192)
	if err != nil {
		return nil, err
	}
	var request BootNodeUpdate
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || !ValidID(request.PlanID) ||
		!ValidVersion(request.Version) || !ValidChannel(request.Channel) || !validBootID(request.ScheduledBoot) {
		return nil, errors.New("invalid boot update request")
	}
	switch request.State {
	case "scheduled", "installed", "failed", "recovery_required", "canceled":
	default:
		return nil, errors.New("invalid boot update state")
	}
	return &request, nil
}

func saveBootUpdate(system *os.Root, request BootNodeUpdate) error {
	if _, err := readBootUpdate(system); err != nil {
		return err
	}
	if len(request.Error) > 1024 {
		request.Error = request.Error[:1024]
	}
	data, err := json.Marshal(request)
	if err != nil {
		return err
	}
	return writeOfflineConstant(system, bootUpdateRequest, string(data)+"\n", 0600)
}

func bootUpdateTrigger(system *os.Root) (owned, exists bool, err error) {
	info, err := system.Lstat(bootUpdateTriggerPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	uid, _ := nodeOwner(info)
	if info.Mode()&os.ModeSymlink == 0 || uid != 0 {
		return false, true, nil
	}
	path, err := system.Readlink(bootUpdateTriggerPath)
	return path == bootUpdateDirectory, true, err
}

func rejectOtherUpdateTrigger(system *os.Root) error {
	if _, err := system.Lstat("etc/system-update"); err == nil {
		return errors.New("another offline updater reserved /etc/system-update")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func createBootUpdateTrigger(system *os.Root) error {
	if err := system.Symlink(bootUpdateDirectory, bootUpdateTriggerPath); err != nil {
		return err
	}
	return syncDirectory(system)
}

func removeBootUpdateTrigger(system *os.Root) error {
	owned, _, err := bootUpdateTrigger(system)
	if err != nil {
		return err
	}
	if !owned {
		return errors.New("the boot update reservation has changed")
	}
	if err := system.Remove(bootUpdateTriggerPath); err != nil {
		return err
	}
	return syncDirectory(system)
}

func installBootUpdateUnit(ctx context.Context, system *os.Root) error {
	const unit = "etc/systemd/system/" + bootUpdateUnit
	const want = "etc/systemd/system/system-update.target.wants/" + bootUpdateUnit
	if err := validateNodeParent(system, want, true, false); err != nil {
		return err
	}
	state := bootstrapConstantState(bootUpdateUnitBody, 0644)
	current, err := inspectInstalledFile(ctx, system, unit, nil, state.Size)
	if err != nil || (current != nil && !sameNodeFile(current, &state)) {
		return errors.Join(err, errors.New("the existing BBHyper update service has an unexpected definition"))
	}
	if current == nil {
		if err := writeBootstrapConstant(system, unit, bootUpdateUnitBody, 0644, "bbh-system-update"); err != nil {
			return err
		}
	}
	link, err := system.Readlink(want)
	if errors.Is(err, os.ErrNotExist) {
		if err := system.Symlink("../"+bootUpdateUnit, want); err != nil {
			return err
		}
		return syncNodeSubdirectory(system, "etc/systemd/system/system-update.target.wants")
	}
	if err != nil || link != "../"+bootUpdateUnit {
		return errors.Join(err, errors.New("the existing BBHyper update service link has an unexpected destination"))
	}
	return nil
}

func currentBootID() (string, error) {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(data))
	if !validBootID(id) {
		return "", errors.New("invalid Linux boot ID")
	}
	return id, nil
}

func validBootID(id string) bool {
	if len(id) != 36 {
		return false
	}
	bytes, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	return err == nil && len(bytes) == 16
}

func loadBootUpdateTrust(system *os.Root) ([]ed25519.PublicKey, error) {
	if err := validateNodeParent(system, bootUpdateTrust+"/.checked", false, false); err != nil {
		return nil, err
	}
	trust, err := system.OpenRoot(bootUpdateTrust)
	if err != nil {
		return nil, err
	}
	defer trust.Close()
	entries, err := fs.ReadDir(trust.FS(), ".")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".pem") {
			continue
		}
		info, err := trust.Lstat(entry.Name())
		if err != nil {
			return nil, err
		}
		uid, _ := nodeOwner(info)
		if !info.Mode().IsRegular() || uid != 0 || info.Mode().Perm()&0022 != 0 {
			return nil, errors.New("boot update public keys must be root-owned regular files protected from writes")
		}
	}
	return readPublicKeys(trust)
}
