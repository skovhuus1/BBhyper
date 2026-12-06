//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/cluster-engine"
)

var ErrLiveMigrationSource = errors.New("the live migration source could not be fenced")

type liveMigrationSourceRecord struct {
	CPU     LiveMigrationCPU       `json:"cpu,omitzero"`
	Request LiveMigrationVMRequest `json:"request"`
	Group   string                 `json:"group"`
	PID     int32                  `json:"pid"`
}

type liveMigrationUnit struct {
	state      string
	invocation string
	group      string
	pid        uint64
}

// FenceLiveMigrationSource stops the exact source QEMU after it has sent its
// final migration state. It requires a completed QMP migration and a verified
// process exit.
func FenceLiveMigrationSource(ctx context.Context, input LiveMigrationVMRequest) (cluster.FenceProof, error) {
	err := withAuthorizedLiveMigrationSource(ctx, input, cluster.ConfirmHostLiveMigrationCutover, func(socket, unit string) error {
		if err := checkNoLiveMigrationSourceMirror(DefinitionsDir, input.Handoff.ID); err != nil {
			return err
		}
		if _, err := os.Lstat(filepath.Join(DefinitionsDir, liveMigrationDiskFenceName(input.Handoff.ID))); !errors.Is(err, os.ErrNotExist) {
			return errors.Join(cluster.ErrLiveMigrationNotReady, err)
		}
		if err := retireLiveMigrationSource(ctx, input, DefinitionsDir, socket, unit); err != nil {
			return err
		}
		return clearLiveMigrationTransport(input.Handoff, false)
	})
	if err != nil {
		return cluster.FenceProof{}, fmt.Errorf("%w: %w", ErrLiveMigrationSource, err)
	}
	return liveMigrationFenceProof(input), nil
}

func liveMigrationFenceProof(input LiveMigrationVMRequest) cluster.FenceProof {
	return cluster.FenceProof{Handoff: input.Handoff, Evidence: "live-source-retired:" + input.Invocation}
}

func withAuthorizedLiveMigrationSource(ctx context.Context, input LiveMigrationVMRequest,
	authorize func(context.Context, string, cluster.NodeBoot, cluster.Handoff) error, action func(string, string) error,
) error {
	if !input.Valid() || input.usesReservedDisk() {
		return cluster.ErrOwnershipConflict
	}
	preparation := LiveMigrationPreparation{Handoff: input.Handoff, DefinitionRevision: input.DefinitionRevision}
	return withAuthorizedLiveMigrationDefinition(ctx, preparation, authorize, func(_ Definition, socket, unit string) error {
		return action(socket, unit)
	})
}

func withAuthorizedLiveMigrationDefinition(ctx context.Context, input LiveMigrationPreparation,
	authorize func(context.Context, string, cluster.NodeBoot, cluster.Handoff) error, action func(Definition, string, string) error,
) error {
	if os.Geteuid() != 0 || !input.Valid() {
		return cluster.ErrOwnershipConflict
	}
	node, err := localOwnershipNode()
	if err != nil {
		return err
	}
	vm := input.Handoff.Previous.VM.ID
	return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		current, err := Load(DefinitionsDir, vm)
		if err != nil {
			return err
		}
		if !input.matchesDefinition(current) {
			return cluster.ErrOwnershipConflict
		}
		if err := EnsureVMStorageMoveIdle(DefinitionsDir, vm); err != nil {
			return err
		}
		if err := authorize(ctx, ownershipDirectory, node, input.Handoff); err != nil {
			return err
		}
		return action(current, SocketPath(vm), "bbhyper-vm@"+vm+".service")
	})
}

// retireLiveMigrationSource keeps a durable witness before asking QEMU to quit.
// It can recover a lost quit response without treating a different invocation
// or a guest stopped before migration as sufficient evidence.
func retireLiveMigrationSource(ctx context.Context, input LiveMigrationVMRequest, journal, socket, unitName string) error {
	if !input.Valid() || !trustedLiveMigrationJournal(journal) {
		return ErrLiveMigrationSource
	}
	vm := input.Handoff.Previous.VM.ID
	name := ".live-source-" + vm + "-" + input.Handoff.ID + ".json"
	var record liveMigrationSourceRecord
	err := readPrivateJobRecord(journal, name, &record)
	switch {
	case err == nil:
		if record.Request != input || record.PID <= 1 || !validLiveMigrationUnitGroup(record.Group, unitName) {
			return ErrLiveMigrationSource
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return err
	}
	unit, err := readLiveMigrationUnit(ctx, unitName)
	if err != nil {
		return err
	}
	if record.PID != 0 {
		stopped, err := liveMigrationUnitEmpty(unit, record.Request.Invocation, record.Group)
		if err != nil || stopped {
			return err
		}
		if unit.state == "deactivating" {
			return awaitLiveMigrationUnitExit(ctx, unitName, record.Request.Invocation, record.Group)
		}
	}
	if unit.state != "active" || unit.invocation != input.Invocation || unit.pid <= 1 ||
		!validLiveMigrationUnitGroup(unit.group, unitName) {
		return ErrLiveMigrationSource
	}

	observed := false
	err = withMonitor(ctx, socket, func(monitor *qmp) error {
		pid, err := liveMigrationMonitorPID(monitor, unit.group)
		if err != nil {
			return err
		}
		var runtime Status
		var migration struct {
			Status string `json:"status"`
		}
		if err := monitor.call("query-status", &runtime); err != nil {
			return err
		}
		if err := monitor.call("query-migrate", &migration); err != nil {
			return err
		}
		identity, err := qemuMigrationTLSIdentity(monitor)
		if err != nil {
			return err
		}
		if runtime.Running || runtime.State != "postmigrate" || migration.Status != "completed" ||
			identity != liveMigrationTLSPrefix+input.Handoff.ID {
			return ErrLiveMigrationSource
		}
		if record.PID == 0 {
			record = liveMigrationSourceRecord{Request: input, Group: unit.group, PID: pid}
			if err := writePrivateJobRecord(journal, name, record); err != nil {
				return err
			}
		} else if record.Group != unit.group || record.PID != pid {
			return ErrLiveMigrationSource
		}
		observed = true
		return monitor.call("quit", nil)
	})
	if err != nil && !observed {
		return err
	}
	// The monitor can disappear as QEMU exits, including before its reply.
	return awaitLiveMigrationUnitExit(ctx, unitName, record.Request.Invocation, record.Group)
}

func trustedLiveMigrationJournal(journal string) bool {
	var directory unix.Stat_t
	return unix.Lstat(journal, &directory) == nil && directory.Mode&unix.S_IFMT == unix.S_IFDIR &&
		directory.Uid == 0 && directory.Mode&0022 == 0
}

func liveMigrationMonitorPID(monitor *qmp, group string) (int32, error) {
	peer, err := liveMigrationMonitorPeer(monitor, group)
	if err != nil {
		return 0, err
	}
	return peer.Pid, nil
}

func liveMigrationMonitorPeer(monitor *qmp, group string) (*unix.Ucred, error) {
	conn, ok := monitor.conn.(*net.UnixConn)
	if !ok {
		return nil, ErrLiveMigrationSource
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, err
	}
	var peer *unix.Ucred
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		peer, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return nil, err
	}
	if sockErr != nil {
		return nil, sockErr
	}
	if peer == nil || peer.Pid <= 1 {
		return nil, ErrLiveMigrationSource
	}
	base := "/proc/" + strconv.Itoa(int(peer.Pid))
	groupFile, err := os.ReadFile(filepath.Join(base, "cgroup"))
	if err != nil {
		return nil, err
	}
	var sameGroup bool
	for line := range strings.SplitSeq(string(groupFile), "\n") {
		if path, ok := strings.CutPrefix(line, "0::"); ok {
			sameGroup = path == group
			break
		}
	}
	exe, err := os.Stat(filepath.Join(base, "exe"))
	if err != nil {
		return nil, err
	}
	qemu, err := os.Stat(QEMU)
	if err != nil {
		return nil, err
	}
	if !sameGroup || !os.SameFile(exe, qemu) {
		return nil, ErrLiveMigrationSource
	}
	return peer, nil
}

func readLiveMigrationUnit(ctx context.Context, id string) (liveMigrationUnit, error) {
	probe, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	output, err := exec.CommandContext(probe, "/usr/bin/systemctl", "show",
		"--property=Id,ActiveState,InvocationID,MainPID,ControlGroup,LoadState", id).Output()
	if err != nil {
		return liveMigrationUnit{}, err
	}
	values := make(map[string]string)
	for line := range strings.SplitSeq(string(output), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			values[name] = value
		}
	}
	if values["Id"] != id || values["ActiveState"] == "" {
		return liveMigrationUnit{}, ErrLiveMigrationSource
	}
	var pid uint64
	if values["MainPID"] != "" {
		pid, err = strconv.ParseUint(values["MainPID"], 10, 64)
		if err != nil {
			return liveMigrationUnit{}, err
		}
	} else if values["LoadState"] != "not-found" {
		return liveMigrationUnit{}, ErrLiveMigrationSource
	}
	return liveMigrationUnit{state: values["ActiveState"], invocation: values["InvocationID"], group: values["ControlGroup"], pid: pid}, nil
}

func validLiveMigrationUnitGroup(group, unitName string) bool {
	return filepath.IsAbs(group) && filepath.Clean(group) == group && filepath.Base(group) == unitName
}

func liveMigrationUnitEmpty(unit liveMigrationUnit, invocation, group string) (bool, error) {
	if unit.invocation != "" && unit.invocation != invocation &&
		unit.invocation != "00000000000000000000000000000000" {
		return false, ErrLiveMigrationSource
	}
	if (unit.state != "inactive" && unit.state != "failed") || unit.pid != 0 {
		return false, nil
	}
	if unit.group != "" && unit.group != group {
		return false, ErrLiveMigrationSource
	}
	if group == "" {
		return true, nil
	}
	events, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", strings.TrimPrefix(group, "/"), "cgroup.events"))
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	for line := range strings.SplitSeq(string(events), "\n") {
		switch line {
		case "populated 0":
			return true, nil
		case "populated 1":
			return false, nil
		}
	}
	return false, ErrLiveMigrationSource
}

func awaitLiveMigrationUnitExit(ctx context.Context, unitName, invocation, group string) error {
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		unit, err := readLiveMigrationUnit(deadline, unitName)
		if err != nil {
			return err
		}
		empty, err := liveMigrationUnitEmpty(unit, invocation, group)
		if err != nil || empty {
			return err
		}
		select {
		case <-deadline.Done():
			return deadline.Err()
		case <-ticker.C:
		}
	}
}
