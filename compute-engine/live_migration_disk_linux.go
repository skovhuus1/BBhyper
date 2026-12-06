//go:build linux

package compute

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

var errLiveMigrationDisk = errors.New("QEMU did not confirm the encrypted migration disk")

// liveMigrationDisk describes the managed local disk of one endpoint. The
// destination has its own volume while the source retains its original disk.
type liveMigrationDisk struct {
	operation string
	disk      mirrorDisk
	size      uint64
}

func (d liveMigrationDisk) tlsID() string    { return "bbhyper-disk-tls-" + d.operation }
func (d liveMigrationDisk) exportID() string { return "bbhyper-disk-" + d.operation }
func (d liveMigrationDisk) targetNode() string {
	return "nbd-" + strings.ReplaceAll(d.operation, "-", "")[:24]
}

func (d liveMigrationDisk) verifyAttached(m *qmp) error {
	if !ValidID(d.operation) || d.size == 0 || (d.disk.Set != zfsSystemDiskFDSet && d.disk.Set != mirrorSpareFDSet) {
		return errLiveMigrationDisk
	}
	medium, err := qmpSystemDisk(m)
	if err != nil {
		return err
	}
	if !d.disk.matches(medium) || medium.Image.Size != d.size || medium.Image.Format != "raw" {
		return errLiveMigrationDisk
	}
	return d.disk.verifyDescriptor(m)
}

func (d liveMigrationDisk) addTLS(m *qmp, credentials, role string) error {
	if !filepath.IsAbs(credentials) {
		return errLiveMigrationDisk
	}
	return m.addMigrationTLS(d.tlsID(), credentials, role)
}

// startExport accepts an already bound migration listener. Only the reserved
// receiver can export its managed system disk, using TLS for every NBD client.
func (d liveMigrationDisk) startExport(m *qmp, listener *os.File, credentials string) error {
	if err := d.verifyAttached(m); err != nil {
		return err
	}
	if err := checkMigrationDiskListener(listener); err != nil {
		return err
	}
	var status Status
	if err := m.call("query-status", &status); err != nil {
		return err
	}
	if status.Running || status.State != "inmigrate" {
		return errLiveMigrationDisk
	}
	if err := d.addTLS(m, credentials, "server"); err != nil {
		return err
	}
	fd := d.exportID()
	if err := m.callWithFile("getfd", map[string]string{"fdname": fd}, listener, nil); err != nil {
		_ = m.callWith("closefd", map[string]string{"fdname": fd}, nil)
		_ = m.callWith("object-del", map[string]string{"id": d.tlsID()}, nil)
		return err
	}
	if err := m.callWith("nbd-server-start", map[string]any{
		"addr":      map[string]any{"type": "fd", "data": map[string]string{"str": fd}},
		"tls-creds": d.tlsID(), "max-connections": 1,
	}, nil); err != nil {
		_ = m.callWith("closefd", map[string]string{"fdname": fd}, nil)
		_ = m.callWith("object-del", map[string]string{"id": d.tlsID()}, nil)
		return err
	}
	if err := m.callWith("block-export-add", map[string]any{
		"type": "nbd", "id": d.exportID(), "name": d.exportID(), "node-name": d.disk.Node, "writable": true,
	}, nil); err != nil {
		return errors.Join(err, m.call("nbd-server-stop", nil), m.callWith("object-del", map[string]string{"id": d.tlsID()}, nil))
	}
	return nil
}

func checkMigrationDiskListener(file *os.File) error {
	if file == nil {
		return errLiveMigrationDisk
	}
	defer runtime.KeepAlive(file)
	fd := int(file.Fd())
	kind, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || kind != unix.SOCK_STREAM {
		return errLiveMigrationDisk
	}
	listening, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
	if err != nil || listening != 1 {
		return errLiveMigrationDisk
	}
	address, err := unix.Getsockname(fd)
	if err != nil {
		return err
	}
	switch address := address.(type) {
	case *unix.SockaddrInet4:
		if address.Port != 0 && !netip.AddrFrom4(address.Addr).IsUnspecified() {
			return nil
		}
	case *unix.SockaddrInet6:
		if address.Port != 0 && !netip.AddrFrom16(address.Addr).Unmap().IsUnspecified() {
			return nil
		}
	}
	return errLiveMigrationDisk
}

// startMirror uses a connected migration socket and the reserved receiver's
// certificate name. The NBD node is used exclusively as a mirror target.
func (d liveMigrationDisk) startMirror(m *qmp, stream *os.File, credentials, destinationName string) error {
	if err := d.attachMirrorTarget(m, stream, credentials, destinationName); err != nil {
		return err
	}
	return d.queueMirror(m)
}

func (d liveMigrationDisk) attachMirrorTarget(m *qmp, stream *os.File, credentials, destinationName string) error {
	if err := d.verifyAttached(m); err != nil {
		return err
	}
	if stream == nil || destinationName == "" {
		return errLiveMigrationDisk
	}
	if err := requireConnectedMigrationSocket(stream); err != nil {
		return err
	}
	if _, err := m.prepareMigrationStream(false); err != nil {
		return err
	}
	if err := d.addTLS(m, credentials, "client"); err != nil {
		return err
	}
	fd := d.exportID()
	if err := m.callWithFile("getfd", map[string]string{"fdname": fd}, stream, nil); err != nil {
		_ = m.callWith("closefd", map[string]string{"fdname": fd}, nil)
		_ = m.callWith("object-del", map[string]string{"id": d.tlsID()}, nil)
		return err
	}
	if err := m.callWith("blockdev-add", map[string]any{
		"driver": "nbd", "node-name": d.targetNode(), "server": map[string]string{"type": "fd", "str": fd},
		"export": d.exportID(), "tls-creds": d.tlsID(), "tls-hostname": destinationName,
	}, nil); err != nil {
		_ = m.callWith("closefd", map[string]string{"fdname": fd}, nil)
		_ = m.callWith("object-del", map[string]string{"id": d.tlsID()}, nil)
		return err
	}
	if err := d.verifyMirrorTarget(m); err != nil {
		return errors.Join(err, d.removeMirrorTarget(m))
	}
	return nil
}

func (d liveMigrationDisk) queueMirror(m *qmp) error {
	return m.callWith("blockdev-mirror", map[string]any{
		"device": d.disk.Node, "target": d.targetNode(), "job-id": mirrorJobID(d.operation),
		"sync": "full", "auto-dismiss": false, "on-source-error": "report", "on-target-error": "report",
	}, nil)
}

func (d liveMigrationDisk) verifyMirrorTarget(m *qmp) error {
	present, err := d.mirrorTargetPresent(m)
	if err != nil {
		return err
	}
	if !present {
		return errLiveMigrationDisk
	}
	return nil
}

func (d liveMigrationDisk) mirrorTargetPresent(m *qmp) (bool, error) {
	var nodes []blockMedium
	if err := m.call("query-named-block-nodes", &nodes); err != nil {
		return false, err
	}
	for _, node := range nodes {
		if node.Name == d.targetNode() {
			if node.Image.Format != "nbd" || node.Image.Size != d.size || node.ReadOnly {
				return false, errLiveMigrationDisk
			}
			return true, nil
		}
	}
	return false, nil
}

// sealMirror takes a synchronized copy while the source is paused. QEMU's
// graceful cancellation of a ready mirror drains its final writes and keeps
// the source disk attached. The caller must own the source pause.
func (d liveMigrationDisk) sealMirror(ctx context.Context, socket string) error {
	requested := false
	job := systemDiskMirror{Job: d.operation}
	return observeMirror(ctx, socket, func(m *qmp) (bool, error) {
		if err := d.verifyAttached(m); err != nil {
			return false, err
		}
		var status Status
		if err := m.call("query-status", &status); err != nil {
			return false, err
		}
		if status.Running || (status.State != "paused" && status.State != "finish-migrate") {
			return false, errLiveMigrationDisk
		}
		current, err := job.currentJob(m)
		if err != nil {
			return false, err
		}
		if current.Error != "" {
			return false, errLiveMigrationDisk
		}
		if requested {
			return current.Status == "concluded", nil
		}
		if current.Status != "ready" {
			return false, errLiveMigrationDisk
		}
		if err := d.verifyMirrorTarget(m); err != nil {
			return false, err
		}
		requested = true
		return false, m.callWith("block-job-cancel", map[string]any{"device": mirrorJobID(d.operation), "force": false}, nil)
	})
}

func (d liveMigrationDisk) closeMirror(m *qmp) error {
	if err := d.verifyAttached(m); err != nil {
		return err
	}
	job := systemDiskMirror{Job: d.operation}
	current, err := job.currentJob(m)
	if err != nil {
		return err
	}
	if current.Status != "concluded" || current.Error != "" {
		return errLiveMigrationDisk
	}
	if err := d.verifyMirrorTarget(m); err != nil {
		return err
	}
	if err := m.callWith("job-dismiss", map[string]string{"id": mirrorJobID(d.operation)}, nil); err != nil {
		return err
	}
	return d.removeMirrorTarget(m)
}

func (d liveMigrationDisk) removeMirrorTarget(m *qmp) error {
	if err := m.callWith("blockdev-del", map[string]string{"node-name": d.targetNode()}, nil); err != nil {
		return err
	}
	return m.callWith("object-del", map[string]string{"id": d.tlsID()}, nil)
}

func (d liveMigrationDisk) stopExport(m *qmp) error {
	exported, err := d.exported(m)
	if err != nil {
		return err
	}
	if !exported {
		return errLiveMigrationDisk
	}
	if err := m.callWith("block-export-del", map[string]string{"id": d.exportID(), "mode": "safe"}, nil); err != nil {
		return err
	}
	if err := m.call("nbd-server-stop", nil); err != nil {
		return err
	}
	return m.callWith("object-del", map[string]string{"id": d.tlsID()}, nil)
}

func (d liveMigrationDisk) exported(m *qmp) (bool, error) {
	if err := d.verifyAttached(m); err != nil {
		return false, err
	}
	var exports []struct {
		ID           string `json:"id"`
		Type         string `json:"type"`
		Node         string `json:"node-name"`
		ShuttingDown bool   `json:"shutting-down"`
	}
	if err := m.call("query-block-exports", &exports); err != nil {
		return false, err
	}
	if len(exports) == 0 {
		return false, nil
	}
	if len(exports) != 1 || exports[0].ID != d.exportID() || exports[0].Type != "nbd" ||
		exports[0].Node != d.disk.Node || exports[0].ShuttingDown {
		return false, errLiveMigrationDisk
	}
	return true, nil
}
