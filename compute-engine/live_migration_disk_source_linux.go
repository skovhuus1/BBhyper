//go:build linux

package compute

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"virtualization-platform/cluster-engine"
)

// ConnectLiveMigrationDisk starts the source mirror or reads its current
// state. Only the reserved source boot can give its exact QEMU process the
// connection to the certified receiver.
func ConnectLiveMigrationDisk(ctx context.Context, input LiveMigrationDiskConnection) (LiveMigrationDiskProgress, error) {
	var progress LiveMigrationDiskProgress
	if !input.Valid() {
		return progress, ErrLiveMigrationPeer
	}
	plan := input.Plan
	endpoint := plan.Network.Source
	if err := checkMigrationLink(ctx, endpoint); err != nil {
		return progress, err
	}
	stream := plan.Stream
	err := withAuthorizedLiveMigrationTLSEndpoint(ctx, stream.Local, false, func(socket, unit string, sourcePID int32) error {
		vm, err := Load(DefinitionsDir, stream.Local.Handoff.Previous.VM.ID)
		if err != nil {
			return err
		}
		return withCertifiedMigrationMonitor(ctx, stream, liveMigrationKeyDirectory, socket, unit, sourcePID,
			func(probe context.Context, monitor *qmp, peer *unix.Ucred, identity *LiveMigrationTLSIdentity, remote LiveMigrationTLSRequest) error {
				disk, err := captureLiveMigrationSourceDisk(monitor, vm, stream.Local.Handoff.ID)
				if err != nil {
					return err
				}
				progress, err = disk.connectMirror(monitor, DefinitionsDir, stream.Local, input.Offer, func() error {
					file, err := dialLiveMigrationDisk(probe, input.Offer.Address, endpoint.Address, endpoint.Interface)
					if err != nil {
						return fmt.Errorf("%w: %w", ErrLiveMigrationNetworkDown, err)
					}
					defer file.Close()
					return withLiveMigrationQEMUCredentials(liveMigrationRuntimeDirectory, identity, stream.TLS, peer,
						func(path string) error { return disk.startMirror(monitor, file, path, remote.DNSName()) })
				})
				return err
			})
	})
	return progress, err
}

func captureLiveMigrationSourceDisk(monitor *qmp, vm Definition, operation string) (liveMigrationDisk, error) {
	medium, err := qmpSystemDisk(monitor)
	if err != nil {
		return liveMigrationDisk{}, err
	}
	path, exists := strings.CutPrefix(medium.File, "/dev/fdset/")
	slot, err := strconv.Atoi(path)
	if !exists || err != nil || !vm.ZFSVolume.Valid() {
		return liveMigrationDisk{}, errLiveMigrationDisk
	}
	return liveMigrationDisk{
		operation: operation, size: vm.SystemDiskBytes(),
		disk: mirrorDisk{Node: medium.Name, Set: slot, Volume: vm.ZFSVolume.VolumeGUID},
	}, nil
}

func dialLiveMigrationDisk(ctx context.Context, address netip.AddrPort, source netip.Addr, device string) (*os.File, error) {
	dialer := net.Dialer{
		Timeout:   liveMigrationAdmissionTime,
		Control:   migrationSocketControl(device),
		LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(source, 0)),
	}
	connection, err := dialer.DialContext(ctx, "tcp", address.String())
	if err != nil {
		return nil, err
	}
	defer connection.Close()
	return connection.(*net.TCPConn).File()
}

type liveMigrationDiskSourceRecord struct {
	Source    LiveMigrationVMRequest
	Offer     LiveMigrationDiskOffer
	Disk      mirrorDisk
	SizeBytes uint64
	Confirmed bool
	SealState string
}

func liveMigrationDiskSourceName(operation string) string {
	return ".live-disk-source-" + operation + ".json"
}

func (d liveMigrationDisk) connectMirror(monitor *qmp, journal string, source LiveMigrationVMRequest, offer LiveMigrationDiskOffer,
	start func() error,
) (LiveMigrationDiskProgress, error) {
	var progress LiveMigrationDiskProgress
	if !source.Valid() || source.usesReservedDisk() || source.Handoff.ID != d.operation {
		return progress, cluster.ErrOwnershipConflict
	}
	if err := d.verifyAttached(monitor); err != nil {
		return progress, err
	}
	job := systemDiskMirror{Job: d.operation}
	active, present, err := job.findJob(monitor)
	if err != nil {
		return progress, err
	}
	target, err := d.mirrorTargetPresent(monitor)
	if err != nil {
		return progress, err
	}
	name := liveMigrationDiskSourceName(d.operation)
	var saved liveMigrationDiskSourceRecord
	want := liveMigrationDiskSourceRecord{Source: source, Offer: offer, Disk: d.disk, SizeBytes: d.size}
	err = readPrivateJobRecord(journal, name, &saved)
	existing := err == nil
	if existing {
		if saved.SealState != "" {
			return progress, ErrLiveMigrationTransferFailed
		}
		want.Confirmed = saved.Confirmed
		if saved != want {
			return progress, cluster.ErrOwnershipConflict
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return progress, err
	} else if present || target {
		return progress, cluster.ErrOwnershipConflict
	}
	if !present {
		if want.Confirmed {
			return progress, ErrLiveMigrationTransferFailed
		}
		if _, err := monitor.prepareMigrationStream(false); err != nil {
			return progress, cluster.ErrLiveMigrationNotReady
		}
		if !existing {
			if err := writePrivateJobRecord(journal, name, want); err != nil {
				return progress, err
			}
		}
		switch {
		case target:
			// A prior call finished opening NBD but did not start the job.
			err = d.queueMirror(monitor)
		default:
			if existing {
				if err := d.clearMirrorTLS(monitor); err != nil {
					return progress, err
				}
			}
			err = start()
		}
		if err != nil {
			return progress, err
		}
		active, err = job.currentJob(monitor)
		if err != nil {
			return progress, err
		}
		target, err = d.mirrorTargetPresent(monitor)
		if err != nil {
			return progress, err
		}
	}
	if !target || active.Error != "" {
		return progress, ErrLiveMigrationTransferFailed
	}
	switch active.Status {
	case "created", "running":
		progress.State = LiveMigrationDiskCopying
	case "ready":
		progress.State = LiveMigrationDiskSynchronized
	default:
		return LiveMigrationDiskProgress{}, ErrLiveMigrationTransferFailed
	}
	if !want.Confirmed {
		want.Confirmed = true
		err = savePrivateJobRecord(journal, name, want, true)
	} else {
		err = SyncDefinitions(journal)
	}
	if err != nil {
		return LiveMigrationDiskProgress{}, err
	}
	progress.Source, progress.Offer = source, offer
	return progress, nil
}

func cancelLiveMigrationSourceMirror(ctx context.Context, monitor *qmp, journal string, input LiveMigrationVMRequest) error {
	var record liveMigrationDiskSourceRecord
	if err := readPrivateJobRecord(journal, liveMigrationDiskSourceName(input.Handoff.ID), &record); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if record.Source != input || record.SealState != "" {
		return cluster.ErrOwnershipConflict
	}
	return record.mirror().cancelMirror(ctx, monitor)
}

// Stop the copy without pivoting the source. Keep retrying only while QEMU
// reports the same job, and remove only its verified NBD node.
func (d liveMigrationDisk) cancelMirror(ctx context.Context, monitor *qmp) error {
	job := systemDiskMirror{Job: d.operation}
	issued := false
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := d.verifyAttached(monitor); err != nil {
			return err
		}
		active, present, err := job.findJob(monitor)
		if err != nil {
			return err
		}
		if !present || active.Status == "concluded" {
			return d.removeCancelledMirror(monitor, present)
		}
		if !issued && active.Status != "aborting" {
			if err := d.verifyMirrorTarget(monitor); err != nil {
				return err
			}
			if err := monitor.callWith("block-job-cancel", map[string]any{"device": mirrorJobID(d.operation), "force": true}, nil); err != nil {
				return err
			}
			issued = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (d liveMigrationDisk) removeCancelledMirror(monitor *qmp, jobPresent bool) error {
	target, err := d.mirrorTargetPresent(monitor)
	if err != nil {
		return err
	}
	if jobPresent {
		if err := monitor.callWith("job-dismiss", map[string]string{"id": mirrorJobID(d.operation)}, nil); err != nil {
			return err
		}
	}
	if target {
		if err := monitor.callWith("blockdev-del", map[string]string{"node-name": d.targetNode()}, nil); err != nil {
			return err
		}
	}
	return d.clearMirrorTLS(monitor)
}

func (d liveMigrationDisk) clearMirrorTLS(monitor *qmp) error {
	fd := d.exportID()
	if err := monitor.callWith("closefd", map[string]string{"fdname": fd}, nil); err != nil {
		var unavailable qmpRejection
		if !errors.As(err, &unavailable) || unavailable.description != fmt.Sprintf("File descriptor named '%s' not found", fd) {
			return err
		}
	}
	var objects []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := monitor.callWith("qom-list", map[string]string{"path": "/objects"}, &objects); err != nil {
		return err
	}
	for _, object := range objects {
		if object.Name == d.tlsID() {
			if object.Type != "child<tls-creds-x509>" {
				return errLiveMigrationDisk
			}
			return monitor.callWith("object-del", map[string]string{"id": d.tlsID()}, nil)
		}
	}
	return nil
}

func checkNoLiveMigrationSourceMirror(journal, operation string) error {
	_, err := os.Lstat(filepath.Join(journal, liveMigrationDiskSourceName(operation)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return errors.Join(cluster.ErrLiveMigrationNotReady, err)
}

func removeLiveMigrationSourceMirrorRecord(journal, operation string) error {
	err := os.Remove(filepath.Join(journal, liveMigrationDiskSourceName(operation)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return SyncDefinitions(journal)
}
