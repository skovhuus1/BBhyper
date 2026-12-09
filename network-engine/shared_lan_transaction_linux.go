package network

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	sharedLANStateDir    = "/var/lib/bbhyper/shared-lan"
	sharedLANJournal     = sharedLANStateDir + "/transaction.json"
	sharedLANBootDropIn  = "/etc/systemd/system/networking.service.d/70-bbhyper-shared-lan.conf"
	sharedLANWatchdog    = "bbh-shared-lan-watchdog.timer"
	sharedLANBootContent = "[Unit]\nWants=bbh-shared-lan-boot.service\nAfter=bbh-shared-lan-boot.service\n"
)

//go:embed shared-lan-runtime/*.service shared-lan-runtime/*.timer
var sharedLANRuntime embed.FS

type sharedLANTransaction struct {
	Plan        SharedLANPlan `json:"plan"`
	ID          string        `json:"id"`
	Status      string        `json:"status"`
	BootID      string        `json:"bootId"`
	Deadline    int64         `json:"deadline"`
	ProfilePath string        `json:"profilePath"`
	ProfileMode fs.FileMode   `json:"profileMode"`
	ProfileGID  int           `json:"profileGid"`
	Original    []byte        `json:"original"`
	Candidate   []byte        `json:"candidate"`
}

func sharedLANBootClock() (string, int64, error) {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", 0, err
	}
	var clock unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &clock); err != nil {
		return "", 0, err
	}
	return strings.TrimSpace(string(raw)), clock.Sec, nil
}

func sharedLANTransactionState(record sharedLANTransaction) (SharedLANState, error) {
	if record.Status == "" {
		return SharedLANState{Status: "idle"}, nil
	}
	state := SharedLANState{Status: record.Status, ID: record.ID, Plan: &record.Plan}
	iface, err := net.InterfaceByName(record.Plan.Device.Interface)
	state.Plan.LinkUp = err == nil && iface.HardwareAddr.String() == record.Plan.Device.MAC && iface.Flags&net.FlagRunning != 0
	if record.Status == "applying" || record.Status == "pending" {
		boot, now, err := sharedLANBootClock()
		if err != nil {
			return SharedLANState{}, err
		}
		if boot == record.BootID {
			state.SecondsRemaining = int(max(0, record.Deadline-now))
		}
	}
	return state, nil
}

func withSharedLANTransaction(ctx context.Context, work func(sharedLANTransaction) (SharedLANState, error)) (SharedLANState, error) {
	if os.Geteuid() != 0 {
		return SharedLANState{}, sharedLANConfigError("shared LAN operations require local root access")
	}
	if err := os.MkdirAll(sharedLANStateDir, 0700); err != nil {
		return SharedLANState{}, err
	}
	var dir unix.Stat_t
	if err := unix.Lstat(sharedLANStateDir, &dir); err != nil {
		return SharedLANState{}, err
	}
	if dir.Mode&unix.S_IFMT != unix.S_IFDIR || dir.Mode&0o777 != 0700 || dir.Uid != 0 {
		return SharedLANState{}, sharedLANConfigError("the shared LAN journal directory must be protected by root")
	}
	var state SharedLANState
	err := withLock(ctx, filepath.Join(sharedLANStateDir, "lock"), func() error {
		record, err := readSharedLANTransaction()
		if err != nil {
			return err
		}
		state, err = work(record)
		return err
	})
	return state, err
}

func readSharedLANTransaction() (sharedLANTransaction, error) {
	var record sharedLANTransaction
	data, err := readProtectedSharedLANFile(sharedLANJournal, 512<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return record, nil
	}
	if err != nil {
		return record, err
	}
	if err := json.Unmarshal(data, &record); err != nil || !record.valid() {
		return sharedLANTransaction{}, errors.Join(sharedLANConfigError("the shared LAN journal is invalid"), err)
	}
	return record, nil
}

func (record sharedLANTransaction) valid() bool {
	if record.Status != "applying" && record.Status != "pending" && record.Status != "confirmed" &&
		record.Status != "rolled_back" && record.Status != "needs_review" {
		return false
	}
	profile := record.ProfilePath == ifupdownConfig || (filepath.Dir(record.ProfilePath) == ifupdownParts &&
		!strings.HasPrefix(filepath.Base(record.ProfilePath), ".") && filepath.Clean(record.ProfilePath) == record.ProfilePath)
	return profile && uplinkOperation.MatchString(record.ID) && uplinkOperation.MatchString(record.BootID) &&
		record.Plan.Device.Valid() && record.Plan.ManagementDevice == sharedManagementInterface &&
		record.Plan.PortGroup.VLAN >= 2 && record.Plan.PortGroup.VLAN <= MaxVLAN &&
		ValidRevision(record.Plan.PortGroup.Generation) && len(record.Original) != 0 && len(record.Candidate) != 0 &&
		record.ProfileMode == record.ProfileMode.Perm() && record.ProfileMode&0o022 == 0 &&
		record.ProfileGID >= 0
}

func saveSharedLANTransaction(record sharedLANTransaction) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return replaceSharedLANFile(sharedLANJournal, data, 0600, 0)
}

func replaceSharedLANFile(path string, data []byte, mode fs.FileMode, gid int) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".bbhyper-shared-lan-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writeErr := file.Chown(0, gid)
	if writeErr == nil {
		writeErr = file.Chmod(mode)
	}
	if writeErr == nil {
		_, writeErr = file.Write(data)
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	return syncSharedLANDirectory(filepath.Dir(path))
}

func syncSharedLANDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func setSharedLANBootDropIn(enabled bool) error {
	data, err := readIfupdownConfig(sharedLANBootDropIn)
	switch {
	case errors.Is(err, fs.ErrNotExist) && !enabled:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(filepath.Dir(sharedLANBootDropIn), 0755); err != nil {
			return err
		}
		return replaceSharedLANFile(sharedLANBootDropIn, []byte(sharedLANBootContent), 0644, 0)
	case err != nil:
		return err
	case string(data) != sharedLANBootContent:
		return sharedLANConfigError("the shared LAN boot configuration changed outside BBHyper")
	case enabled:
		return nil
	}
	if err := os.Remove(sharedLANBootDropIn); err != nil {
		return err
	}
	return syncSharedLANDirectory(filepath.Dir(sharedLANBootDropIn))
}

// GetSharedLANState reads the last transaction without affecting connectivity.
func GetSharedLANState(ctx context.Context) (SharedLANState, error) {
	if err := ctx.Err(); err != nil {
		return SharedLANState{}, err
	}
	record, err := readSharedLANTransaction()
	if err != nil {
		return SharedLANState{}, err
	}
	return sharedLANTransactionState(record)
}

func ApplySharedLAN(ctx context.Context, vlan uint16, revision string) (SharedLANState, error) {
	if !ValidRevision(revision) {
		return SharedLANState{}, ErrUplinkChanged
	}
	return withSharedLANTransaction(ctx, func(existing sharedLANTransaction) (SharedLANState, error) {
		if existing.Plan.Revision == revision && existing.Plan.PortGroup.VLAN == vlan && existing.Status != "rolled_back" {
			return sharedLANTransactionState(existing)
		}
		if existing.Status != "" && existing.Status != "rolled_back" {
			return SharedLANState{}, sharedLANConfigError("another shared LAN setup must be restored before this change")
		}
		plan, profile, err := planSharedLAN(ctx, vlan)
		if err != nil {
			return SharedLANState{}, err
		}
		if plan.Revision != revision || !plan.LinkUp {
			return SharedLANState{}, ErrUplinkChanged
		}
		var info unix.Stat_t
		if err := unix.Lstat(profile.path, &info); err != nil {
			return SharedLANState{}, err
		}
		current, err := readIfupdownConfig(profile.path)
		if err != nil || !bytes.Equal(current, profile.original) {
			return SharedLANState{}, errors.Join(ErrUplinkChanged, err)
		}
		boot, now, err := sharedLANBootClock()
		if err != nil {
			return SharedLANState{}, err
		}
		id, err := os.ReadFile("/proc/sys/kernel/random/uuid")
		if err != nil {
			return SharedLANState{}, err
		}
		record := sharedLANTransaction{
			Plan: plan, ID: strings.TrimSpace(string(id)), Status: "applying", BootID: boot,
			Deadline: now + sharedLANWindow, ProfilePath: profile.path, ProfileMode: fs.FileMode(info.Mode).Perm(),
			ProfileGID: int(info.Gid), Original: profile.original, Candidate: profile.candidate,
		}
		if !record.valid() {
			return SharedLANState{}, ErrUplinkChanged
		}
		if err := prepareSharedLANRollback(ctx, record); err != nil {
			return SharedLANState{}, err
		}
		if err := activateSharedLAN(ctx, record); err != nil {
			recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 70*time.Second)
			defer cancel()
			restored, restoreErr := restoreSharedLAN(recovery, record, false)
			return restored, errors.Join(err, restoreErr)
		}
		record.Status = "pending"
		if err := saveSharedLANTransaction(record); err != nil {
			return SharedLANState{}, err
		}
		return sharedLANTransactionState(record)
	})
}

func prepareSharedLANRollback(ctx context.Context, record sharedLANTransaction) error {
	if err := prepareSharedLANUnits(); err != nil {
		return err
	}
	if err := setSharedLANBootDropIn(true); err != nil {
		return err
	}
	if _, err := run(ctx, "/usr/bin/systemctl", "daemon-reload"); err != nil {
		return err
	}
	if _, err := run(ctx, "/usr/bin/systemctl", "start", sharedLANWatchdog); err != nil {
		return err
	}
	if _, err := run(ctx, "/usr/bin/systemctl", "is-active", "--quiet", sharedLANWatchdog); err != nil {
		return err
	}
	return saveSharedLANTransaction(record)
}

func prepareSharedLANUnits() error {
	entries, err := sharedLANRuntime.ReadDir("shared-lan-runtime")
	if err != nil {
		return err
	}
	for _, unit := range entries {
		data, err := sharedLANRuntime.ReadFile("shared-lan-runtime/" + unit.Name())
		if err != nil {
			return err
		}
		path := filepath.Join("/etc/systemd/system", unit.Name())
		current, err := readIfupdownConfig(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := replaceSharedLANFile(path, data, 0644, 0); err != nil {
				return err
			}
		case err != nil:
			return err
		case !bytes.Equal(current, data):
			return sharedLANConfigError("an incompatible shared LAN systemd unit is already installed: " + unit.Name())
		}
	}
	return nil
}

func activateSharedLAN(ctx context.Context, record sharedLANTransaction) error {
	if _, err := run(ctx, "/usr/sbin/ifdown", record.Plan.Device.Interface); err != nil {
		return err
	}
	if err := attachSharedLAN(ctx, record); err != nil {
		return err
	}
	current, err := readIfupdownConfig(record.ProfilePath)
	if err != nil || !bytes.Equal(current, record.Original) {
		return errors.Join(ErrUplinkChanged, err)
	}
	if err := replaceSharedLANFile(record.ProfilePath, record.Candidate, record.ProfileMode, record.ProfileGID); err != nil {
		return err
	}
	if _, err := run(ctx, "/usr/sbin/ifup", sharedManagementInterface); err != nil {
		return err
	}
	return verifySharedLANRoute(ctx, record.Plan, sharedManagementInterface)
}

func ConfirmSharedLAN(ctx context.Context, id string) (SharedLANState, error) {
	return confirmSharedLAN(ctx, id, netip.Addr{}, netip.Addr{})
}

// ConfirmSharedLANFrom verifies the return path to the authenticated controller
// or browser while holding the same lock as the durable confirmation.
func ConfirmSharedLANFrom(ctx context.Context, id string, peer, destination netip.Addr) (SharedLANState, error) {
	if !peer.IsGlobalUnicast() || peer.Zone() != "" ||
		(destination.IsValid() && (!destination.IsGlobalUnicast() || destination.Zone() != "")) {
		return SharedLANState{}, ErrSharedLANPath
	}
	return confirmSharedLAN(ctx, id, peer.Unmap(), destination.Unmap())
}

func confirmSharedLAN(ctx context.Context, id string, peer, destination netip.Addr) (SharedLANState, error) {
	if !uplinkOperation.MatchString(id) {
		return SharedLANState{}, ErrUplinkChanged
	}
	return withSharedLANTransaction(ctx, func(record sharedLANTransaction) (SharedLANState, error) {
		if record.ID != id {
			return SharedLANState{}, ErrUplinkChanged
		}
		if record.Status == "confirmed" {
			return sharedLANTransactionState(record)
		}
		if record.Status != "pending" {
			return SharedLANState{}, ErrUplinkChanged
		}
		boot, now, err := sharedLANBootClock()
		if err != nil {
			return SharedLANState{}, err
		}
		if boot != record.BootID || now >= record.Deadline {
			state, err := restoreSharedLAN(ctx, record, false)
			return state, errors.Join(ErrUplinkUnconfirmed, err)
		}
		current, err := readIfupdownConfig(record.ProfilePath)
		if err != nil || !bytes.Equal(current, record.Candidate) {
			return SharedLANState{}, errors.Join(ErrUplinkChanged, err)
		}
		if err := verifySharedLANRoute(ctx, record.Plan, sharedManagementInterface); err != nil {
			return SharedLANState{}, err
		}
		if peer.IsValid() {
			if err := verifySharedLANReply(ctx, record.Plan, peer, destination); err != nil {
				return SharedLANState{}, err
			}
		}
		record.Status = "confirmed"
		if err := saveSharedLANTransaction(record); err != nil {
			return SharedLANState{}, err
		}
		return sharedLANTransactionState(record)
	})
}

func verifySharedLANReply(ctx context.Context, plan SharedLANPlan, peer, destination netip.Addr) error {
	addresses := plan.Addresses
	if destination.IsValid() {
		found := false
		for _, address := range addresses {
			found = found || address.Addr() == destination
		}
		if !found {
			return ErrSharedLANPath
		}
	}
	family := "-4"
	if peer.Is6() {
		family = "-6"
	}
	args := []string{"-j", family, "route", "get", peer.String()}
	if destination.IsValid() {
		args = append(args, "from", destination.String())
	}
	raw, err := run(ctx, "/usr/sbin/ip", args...)
	if err != nil {
		return errors.Join(ErrSharedLANPath, err)
	}
	var routes []struct {
		Device string `json:"dev"`
	}
	if err := json.Unmarshal([]byte(raw), &routes); err != nil || len(routes) != 1 || routes[0].Device != sharedManagementInterface {
		return errors.Join(ErrSharedLANPath, err)
	}
	return nil
}

func RollbackSharedLAN(ctx context.Context, id string) (SharedLANState, error) {
	if !uplinkOperation.MatchString(id) {
		return SharedLANState{}, ErrUplinkChanged
	}
	return withSharedLANTransaction(ctx, func(record sharedLANTransaction) (SharedLANState, error) {
		if record.ID != id {
			return SharedLANState{}, ErrUplinkChanged
		}
		if record.Status == "rolled_back" {
			return sharedLANTransactionState(record)
		}
		return restoreSharedLAN(ctx, record, false)
	})
}

func restoreSharedLAN(ctx context.Context, record sharedLANTransaction, boot bool) (SharedLANState, error) {
	current, err := readIfupdownConfig(record.ProfilePath)
	if err != nil {
		return SharedLANState{}, err
	}
	switch {
	case bytes.Equal(current, record.Original):
	case bytes.Equal(current, record.Candidate):
		if !boot {
			if _, err := run(ctx, "/usr/sbin/ifquery", "--state", sharedManagementInterface); err == nil {
				if _, err := run(ctx, "/usr/sbin/ifdown", sharedManagementInterface); err != nil {
					return SharedLANState{}, err
				}
			}
		}
		if err := replaceSharedLANFile(record.ProfilePath, record.Original, record.ProfileMode, record.ProfileGID); err != nil {
			return SharedLANState{}, err
		}
	default:
		record.Status = "needs_review"
		err := saveSharedLANTransaction(record)
		state, stateErr := sharedLANTransactionState(record)
		return state, errors.Join(ErrUplinkChanged, err, stateErr)
	}
	if err := detachSharedLAN(ctx, record); err != nil {
		return SharedLANState{}, err
	}
	if err := setSharedLANBootDropIn(false); err != nil {
		return SharedLANState{}, err
	}
	if !boot {
		if _, err := run(ctx, "/usr/bin/systemctl", "daemon-reload"); err != nil {
			return SharedLANState{}, err
		}
		if err := verifySharedPhysicalIdentity(record.Plan); err != nil {
			return SharedLANState{}, err
		}
		if _, err := run(ctx, "/usr/sbin/ifup", record.Plan.Device.Interface); err != nil {
			return SharedLANState{}, err
		}
		if err := verifySharedLANRoute(ctx, record.Plan, record.Plan.Device.Interface); err != nil {
			return SharedLANState{}, err
		}
	}
	record.Status = "rolled_back"
	if err := saveSharedLANTransaction(record); err != nil {
		return SharedLANState{}, err
	}
	return sharedLANTransactionState(record)
}

// PrepareSharedLANBoot runs before ifupdown. An unconfirmed change must not
// survive a reboot; a confirmed change needs its virtual device before ifup.
func PrepareSharedLANBoot(ctx context.Context) error {
	_, err := withSharedLANTransaction(ctx, func(record sharedLANTransaction) (SharedLANState, error) {
		switch record.Status {
		case "applying", "pending":
			return restoreSharedLAN(ctx, record, true)
		case "confirmed":
			if err := attachSharedLAN(ctx, record); err != nil {
				state, restoreErr := restoreSharedLAN(ctx, record, true)
				return state, errors.Join(err, restoreErr)
			}
		}
		return SharedLANState{}, nil
	})
	return err
}

func WatchSharedLAN(ctx context.Context) error {
	_, err := withSharedLANTransaction(ctx, func(record sharedLANTransaction) (SharedLANState, error) {
		if record.Status != "applying" && record.Status != "pending" {
			return SharedLANState{}, nil
		}
		boot, now, err := sharedLANBootClock()
		if err != nil {
			return SharedLANState{}, err
		}
		if boot != record.BootID || now >= record.Deadline {
			return restoreSharedLAN(ctx, record, false)
		}
		return SharedLANState{}, nil
	})
	return err
}
