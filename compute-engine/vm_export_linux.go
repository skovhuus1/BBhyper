package compute

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
	"virtualization-platform/network-engine"
)

// ExportLocalVM writes a portable OVA for a stopped VM, without writing to the
// guest or exposing an unfinished archive at the requested destination.
func ExportLocalVM(ctx context.Context, id, target string) (VMExport, error) {
	if os.Geteuid() != 0 {
		return VMExport{}, errors.New("VM export requires root on the destination host")
	}
	return exportLocalVM(ctx, id, target, DefinitionsDir, "/var/lib", network.GroupsDir)
}

func exportLocalVM(ctx context.Context, id, target, definitions, state, groups string) (VMExport, error) {
	return exportVMRevision(ctx, VMExportSpec{VMID: id}, target, definitions, state, groups)
}

func exportVMRevision(ctx context.Context, spec VMExportSpec, target, definitions, state, groups string) (VMExport, error) {
	id := spec.VMID
	name := filepath.Base(target)
	if !ValidID(id) || !filepath.IsAbs(target) || !validISOComponent(name) || !strings.EqualFold(filepath.Ext(name), ".ova") {
		return VMExport{}, errors.New("provide a VM identifier and an absolute .ova destination path")
	}
	root, err := os.OpenRoot(filepath.Dir(target))
	if err != nil {
		return VMExport{}, err
	}
	defer root.Close()
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return VMExport{}, fmt.Errorf("destination archive: %w", err)
	}
	directory, err := root.Open(".")
	if err != nil {
		return VMExport{}, err
	}
	defer directory.Close()

	var vm Definition
	var source openDiskImport
	err = WithDefinitionLock(ctx, definitions, false, func() error {
		var err error
		vm, err = stoppedExportVM(ctx, definitions, id)
		if err != nil {
			return err
		}
		if spec.Revision != "" && vm.Revision() != spec.Revision {
			return ErrExportChanged
		}
		layout, err := InspectVMState(state, id)
		if err != nil {
			return err
		}
		source, err = openColdSystemDisk(ctx, vm, layout)
		return err
	})
	if err != nil {
		return VMExport{}, err
	}
	defer source.file.Close()

	disk, err := newUnpublishedFile(directory, "unpublished VMDK")
	if err != nil {
		return VMExport{}, err
	}
	defer disk.Close()
	capacity, err := exportSystemDisk(ctx, vm, source, disk)
	if err != nil {
		return VMExport{}, err
	}
	size, err := disk.Stat()
	if err != nil {
		return VMExport{}, err
	}
	if err := checkDiskCapacity("/proc/self/fd/"+strconv.FormatUint(uint64(directory.Fd()), 10), uint64(size.Size())+(64<<10)); err != nil {
		return VMExport{}, err
	}
	descriptor, err := encodeExportOVF(vm, size.Size(), capacity, exportOVFAdapters(vm, groups))
	if err != nil {
		return VMExport{}, err
	}
	archive, err := newUnpublishedFile(directory, "unpublished OVA")
	if err != nil {
		return VMExport{}, err
	}
	defer archive.Close()
	digest := sha256.New()
	if err := writeOVA(ctx, io.MultiWriter(archive, digest), descriptor, disk, size.Size()); err != nil {
		return VMExport{}, err
	}
	total, err := archive.Seek(0, io.SeekCurrent)
	if err != nil {
		return VMExport{}, err
	}
	if err := archive.Sync(); err != nil {
		return VMExport{}, err
	}
	err = WithDefinitionLock(ctx, definitions, false, func() error {
		current, err := stoppedExportVM(ctx, definitions, id)
		if err != nil {
			return err
		}
		var after unix.Stat_t
		if err := unix.Fstat(int(source.file.Fd()), &after); err != nil {
			return err
		}
		if current.Revision() != vm.Revision() || importDiskRevision(after) != importDiskRevision(source.info) {
			return ErrExportChanged
		}
		if vm.ZFSVolume.Valid() && verifyColdZFSSystemDisk(ctx, vm, source.file) != nil {
			return ErrExportChanged
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		archivePath := "/proc/self/fd/" + strconv.FormatUint(uint64(archive.Fd()), 10)
		return unix.Linkat(unix.AT_FDCWD, archivePath, int(directory.Fd()), name, unix.AT_SYMLINK_FOLLOW)
	})
	if err != nil {
		return VMExport{}, err
	}
	if err := directory.Sync(); err != nil {
		return VMExport{}, err
	}
	return VMExport{VMID: id, Path: target, SHA256: fmt.Sprintf("%x", digest.Sum(nil)), Bytes: total, VirtualBytes: capacity}, nil
}

func stoppedExportVM(ctx context.Context, directory, id string) (Definition, error) {
	if err := EnsureVMStorageMoveIdle(directory, id); err != nil {
		return Definition{}, err
	}
	vm, err := Load(directory, id)
	if err != nil {
		return Definition{}, err
	}
	if vm.GuestFirmware.TPM2 {
		return Definition{}, ErrExportTPM
	}
	if vm.DataDisks != (VMDataDisks{}) {
		return Definition{}, ErrExportDataDisks
	}
	power, err := PowerState(ctx, id)
	if err != nil {
		return Definition{}, err
	}
	if power != "stopped" {
		return Definition{}, ErrPowerState
	}
	return vm, nil
}

func newUnpublishedFile(directory *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(directory.Fd()), ".", unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, fmt.Errorf("create %s on the destination filesystem: %w", name, err)
	}
	return os.NewFile(uintptr(fd), name), nil
}

func exportSystemDisk(ctx context.Context, vm Definition, source openDiskImport, destination *os.File) (uint64, error) {
	sandbox := diskToolSandbox{credential: diskOwnerCredential(source)}
	if sandbox.credential != nil {
		// qemu-img reopens its descriptors as the source owner. The VMDK inode has no directory entry.
		if err := destination.Chown(int(sandbox.credential.Uid), int(sandbox.credential.Gid)); err != nil {
			return 0, err
		}
	}
	files := []*os.File{source.file, destination}
	format := "qcow2"
	if vm.ZFSVolume.Valid() {
		format = "raw"
	}
	input, err := sandbox.inspectDisk(ctx, files, format, importSource, importSource, format == "qcow2")
	if err != nil {
		return 0, err
	}
	if input.VirtualSize != vm.SystemDiskBytes() {
		return 0, errors.New("system disk capacity differs from the VM definition")
	}
	if _, err := sandbox.image(ctx, files, "convert", "-f", format, "-O", "vmdk",
		"-o", "subformat=streamOptimized", "-c", importSource, importTarget); err != nil {
		return 0, err
	}
	output, err := sandbox.inspectDisk(ctx, files, "vmdk", importTarget, importTarget, false)
	if err != nil {
		return 0, err
	}
	if output.VirtualSize != input.VirtualSize {
		return 0, errors.New("exported disk capacity differs from the source disk")
	}
	if _, err := sandbox.image(ctx, files, "compare", "-f", format, "-F", "vmdk", importSource, importTarget); err != nil {
		return 0, err
	}
	return output.VirtualSize, nil
}

func exportOVFAdapters(vm Definition, groups string) []OVFNetworkAdapter {
	adapters := vm.NetworkAdapters()
	result := make([]OVFNetworkAdapter, 0, len(adapters))
	for _, adapter := range adapters {
		var name string
		if adapter.Connected() {
			name = fmt.Sprintf("VLAN %d", adapter.VLAN)
			group, err := network.Group(groups, adapter.VLAN)
			if err == nil && (adapter.Generation == "" || group.Generation == adapter.Generation) {
				if len(adapters) == 1 {
					name = group.Name
				} else {
					name = group.Name + " · " + name
				}
			}
		}
		result = append(result, OVFNetworkAdapter{Slot: adapter.Slot, SourceNetwork: name, Model: adapter.Model})
	}
	return result
}

func writeOVA(ctx context.Context, output io.Writer, descriptor []byte, disk *os.File, size int64) error {
	archive := tar.NewWriter(output)
	add := func(name string, count int64, source io.Reader) error {
		format := tar.FormatUSTAR
		if count >= 1<<33 {
			format = tar.FormatPAX
		}
		if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: count, Format: format}); err != nil {
			return err
		}
		reader := &importContextReader{ctx: ctx, reader: source}
		_, err := io.CopyN(archive, reader, count)
		return err
	}
	if err := add(ovaOVFName, int64(len(descriptor)), bytes.NewReader(descriptor)); err != nil {
		return err
	}
	diskHash := sha256.New()
	data := io.TeeReader(io.NewSectionReader(disk, 0, size), diskHash)
	if err := add(ovaDiskName, size, data); err != nil {
		return err
	}
	manifest := fmt.Sprintf("SHA256(%s)= %x\n", ovaDiskName, diskHash.Sum(nil))
	if err := add(ovaMFName, int64(len(manifest)), strings.NewReader(manifest)); err != nil {
		return err
	}
	return archive.Close()
}
