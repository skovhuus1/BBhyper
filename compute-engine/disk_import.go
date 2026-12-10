package compute

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

type DiskConversion struct {
	SourceFormat  string `json:"sourceFormat"`
	Format        string `json:"format"`
	VirtualBytes  uint64 `json:"virtualBytes"`
	PackageFormat string `json:"packageFormat,omitempty"`
}

const (
	DiskBusVirtIO = "virtio"
	DiskBusSATA   = "sata"
	importReceipt = ".disk-import.json"
)

type ImportedDisk struct {
	Request       string `json:"request"`
	SourceFormat  string `json:"sourceFormat"`
	VirtualBytes  uint64 `json:"virtualBytes"`
	PackageFormat string `json:"packageFormat,omitempty"`
}

func (d ImportedDisk) sizeGiB() uint64 {
	if d.VirtualBytes == 0 {
		return 0
	}
	return (d.VirtualBytes-1)>>30 + 1
}

func (d ImportedDisk) valid() bool {
	_, err := diskImportDriver(d.SourceFormat)
	return ValidMediaDigest(d.Request) && d.validBytes() && err == nil &&
		(d.PackageFormat == "" || packagedImport(d.PackageFormat))
}

func (d ImportedDisk) validBytes() bool { return ValidDiskGiB(d.sizeGiB()) && d.VirtualBytes%512 == 0 }

func packagedImport(format string) bool { return format == "ovf" || format == "ova" || format == "xva" }

type importContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *importContextReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(data)
}

func validImportSourceFormat(format string) bool {
	_, err := diskImportDriver(format)
	return packagedImport(format) || err == nil
}

func diskImportDriver(format string) (string, error) {
	switch format {
	case "raw", "qcow2", "vhdx", "vmdk":
		return format, nil
	case "vhd":
		return "vpc", nil
	default:
		return "", errors.New("choose raw, qcow2, vhd, vhdx or vmdk")
	}
}

func requireImportedDisk(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 4 {
		return errors.New("the imported system disk is missing or invalid")
	}
	return nil
}

func validateImportedDisk(state string, vm Definition) error {
	if vm.ImportedDisk == (ImportedDisk{}) {
		if _, err := os.Lstat(filepath.Join(state, importReceipt)); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		return errors.New("the VM state is reserved for an imported system disk")
	}
	var original Definition
	var err error
	if vm.SystemDiskStorageID != "" || vm.ZFSVolume.Valid() {
		original, err = readImportReceiptMetadata(state, vm.ID, vm.ImportedDisk.Request)
	} else {
		original, err = readImportedDiskReceipt(state, vm.ID, vm.ImportedDisk.Request)
	}
	if err != nil {
		return err
	}
	if original.ImportedDisk != vm.ImportedDisk {
		return errors.New("the system disk does not match the VM import receipt")
	}
	return nil
}

func readImportedDiskReceipt(dir, id, request string) (Definition, error) {
	if err := requireImportDirectory(dir); err != nil {
		return Definition{}, err
	}
	if err := requireImportedDisk(filepath.Join(dir, "disk.qcow2")); err != nil {
		return Definition{}, err
	}
	return readImportReceiptMetadata(dir, id, request)
}

func readImportReceiptMetadata(dir, id, request string) (Definition, error) {
	if err := requireImportDirectory(dir); err != nil {
		return Definition{}, err
	}
	receipt := filepath.Join(dir, importReceipt)
	info, err := os.Lstat(receipt)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16*1024 || info.Mode().Perm()&0077 != 0 {
		return Definition{}, errors.New("the VM state does not have a valid import receipt")
	}
	file, err := os.Open(receipt)
	if err != nil {
		return Definition{}, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return Definition{}, errors.New("the VM import receipt changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(file, 16*1024+1))
	if err != nil || len(data) > 16*1024 {
		return Definition{}, errors.Join(ErrImportConflict, err)
	}
	var vm Definition
	if json.Unmarshal(data, &vm) != nil || vm.Validate() != nil || vm.ID != id || vm.ImportedDisk.Request != request {
		return Definition{}, errors.New("the VM state belongs to another import")
	}
	return vm, nil
}

func requireImportDirectory(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return ErrVMStateLayout
	}
	return nil
}
