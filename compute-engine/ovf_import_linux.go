package compute

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

type ovfMember struct {
	file         *os.File
	info         unix.Stat_t
	offset, size int64
}

func (member ovfMember) read() *io.SectionReader {
	return io.NewSectionReader(member.file, member.offset, member.size)
}

func (member ovfMember) metadata(max int64) ([]byte, error) {
	if member.size > max {
		return nil, errors.New("OVF descriptor or manifest exceeds its size limit")
	}
	data, err := io.ReadAll(member.read())
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != member.size {
		return nil, io.ErrUnexpectedEOF
	}
	return data, nil
}

type ovfImport struct {
	plan       ovfPlan
	members    map[string]ovfMember
	files      map[string]ovfMember
	manifest   map[string]ovfDigest
	descriptor string
}

func (source *ovfImport) close() {
	for _, file := range source.files {
		file.file.Close()
	}
}

func (source *ovfImport) revision() string {
	names := make([]string, 0, len(source.files))
	for name := range source.files {
		names = append(names, name)
	}
	sort.Strings(names)
	digest := sha256.New()
	for _, name := range names {
		fmt.Fprintf(digest, "%s\x00%s\x00", name, importDiskRevision(source.files[name].info))
	}
	return fmt.Sprintf("%x", digest.Sum(nil))
}

func (source *ovfImport) unchanged() error {
	for _, found := range source.files {
		var current unix.Stat_t
		if err := unix.Fstat(int(found.file.Fd()), &current); err != nil {
			return err
		}
		if importDiskRevision(current) != importDiskRevision(found.info) {
			return ErrImportChanged
		}
	}
	return nil
}

func previewOVFExport(ctx context.Context, origin diskImportOrigin) (DiskImportSource, error) {
	source, err := openOVFExport(ctx, origin, true)
	if err != nil {
		return DiskImportSource{}, err
	}
	defer source.close()
	for _, member := range source.plan.Data {
		data := source.openMember(member.Name, "vmdk")
		info, err := inspectImportDisk(ctx, []*os.File{data.file}, data.driver, data.argument, data.extent)
		if err != nil || info.VirtualSize != member.Capacity {
			return DiskImportSource{}, ErrImportPackage
		}
	}
	disk := source.systemDisk()
	image, err := inspectImportDisk(ctx, []*os.File{disk.file}, disk.driver, disk.argument, disk.extent)
	if err != nil {
		if ctx.Err() != nil {
			return DiskImportSource{}, ctx.Err()
		}
		return DiskImportSource{}, fmt.Errorf("%w: %w", ErrImportFormat, err)
	}
	if image.VirtualSize != source.plan.Capacity {
		return DiskImportSource{}, fmt.Errorf("%w: descriptor capacity differs from the disk", ErrImportPackage)
	}
	if err := source.unchanged(); err != nil {
		return DiskImportSource{}, err
	}
	result := DiskImportSource{Name: filepath.Base(origin.Path), Revision: source.revision(), VirtualBytes: source.plan.Capacity,
		Suggested: source.plan.Suggested, Export: origin.Export}
	if !result.Valid() {
		return DiskImportSource{}, ErrImportPackage
	}
	return result, nil
}

func stageOVF(ctx context.Context, origin diskImportOrigin, vm Definition, request, stage string) (Definition, error) {
	source, err := openOVFExport(ctx, origin, origin.Revision != "")
	if err != nil {
		return Definition{}, err
	}
	defer source.close()
	if origin.Revision != "" && (origin.VirtualBytes != source.plan.Capacity ||
		(origin.Export.HostID == "" && origin.Revision != source.revision())) {
		return Definition{}, ErrImportChanged
	}
	if source.plan.Suggested.PrimaryNICModel != origin.OVFModel || source.plan.Suggested.AdditionalNetworkAdapters != origin.OVFAdapters {
		return Definition{}, ErrImportChanged
	}
	if err := verifyOVFManifest(ctx, source); err != nil {
		return Definition{}, err
	}
	if len(source.plan.Data) > 0 {
		if vm.DataDisks != (VMDataDisks{}) {
			return Definition{}, ErrVMDataDiskConflict
		}
		root, err := os.OpenRoot(stage)
		if err != nil {
			return Definition{}, err
		}
		defer root.Close()
		for _, member := range source.plan.Data {
			d := VMDataDisk{ID: NewID(), Slot: member.Slot, SizeGiB: member.Capacity >> 30}
			if _, err := convertOpenDisk(ctx, source.openMember(member.Name, "vmdk"), member.Capacity, filepath.Join(stage, d.fileName())); err != nil {
				return Definition{}, fmt.Errorf("convert data disk %d: %w", d.Slot, err)
			}
			if err := verifyRestoredVMDataDisk(root, d); err != nil {
				return Definition{}, err
			}
			vm.DataDisks[d.Slot-1] = d
		}
		vm.DataDiskController = true
		if err := source.unchanged(); err != nil {
			return Definition{}, err
		}
	}
	convert := func(target string) (DiskConversion, error) {
		result, err := convertOpenDisk(ctx, source.systemDisk(), source.plan.Capacity, target)
		if err != nil {
			return DiskConversion{}, err
		}
		if err := source.unchanged(); err != nil {
			return DiskConversion{}, err
		}
		result.PackageFormat = origin.Format
		return result, nil
	}
	if vm.SystemDiskStorageID != "" {
		return stageMountedImport(ctx, vm, request, stage, convert)
	}
	disk, err := convert(filepath.Join(stage, "disk.qcow2"))
	if err != nil {
		return Definition{}, err
	}
	return recordImportedDisk(vm, request, stage, disk)
}

func (source *ovfImport) systemDisk() openDiskImport {
	return source.openMember(source.plan.SystemDisk, source.plan.Format)
}
func (source *ovfImport) openMember(name, format string) openDiskImport {
	disk := source.members[name]
	driver, _ := diskImportDriver(format)
	argument, extent := ovfDiskArgument(driver, disk)
	return openDiskImport{file: disk.file, info: disk.info, format: format, driver: driver,
		argument: argument, extent: extent, size: disk.size}
}

func openOVFExport(ctx context.Context, origin diskImportOrigin, trusted bool) (_ *ovfImport, err error) {
	path, format := origin.Path, origin.Format
	name := filepath.Base(path)
	source := &ovfImport{files: make(map[string]ovfMember), members: make(map[string]ovfMember), descriptor: name}
	defer func() {
		if err != nil {
			source.close()
		}
	}()
	main, err := source.openPackage(ctx, origin, name, trusted)
	if err != nil {
		return nil, err
	}
	if format == "ova" {
		source.members, source.descriptor, err = readOVA(main)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrImportPackage, err)
		}
	} else {
		source.members[name] = main
	}
	descriptor := source.members[source.descriptor]
	data, err := descriptor.metadata(maxOVFDescriptor)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImportPackage, err)
	}
	source.plan, err = parseOVF(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImportPackage, err)
	}
	dir := filepath.Dir(path)
	for filename, size := range source.plan.Files {
		if format == "ovf" {
			member, err := source.openFile(filepath.Join(dir, filename), filename, trusted)
			if err != nil {
				return nil, fmt.Errorf("%w: %w", ErrImportPackage, err)
			}
			source.members[filename] = member
		}
		member, exists := source.members[filename]
		if !exists || (size >= 0 && size != member.size) {
			return nil, fmt.Errorf("%w: a referenced file is missing or has the wrong size", ErrImportPackage)
		}
	}
	stem := strings.TrimSuffix(source.descriptor, filepath.Ext(source.descriptor))
	manifest, err := source.findManifest(dir, stem, format, trusted)
	if err != nil {
		return nil, err
	}
	if format == "ova" {
		for member := range source.members {
			_, referenced := source.plan.Files[member]
			if !referenced && member != source.descriptor && member != manifest && !strings.EqualFold(member, stem+".cert") {
				return nil, fmt.Errorf("%w: archive includes an unreferenced file", ErrImportPackage)
			}
		}
	}
	if manifest != "" {
		raw, err := source.members[manifest].metadata(maxOVFManifest)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrImportPackage, err)
		}
		source.manifest, err = parseOVFManifest(raw, source.descriptor, source.plan.Files)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrImportPackage, err)
		}
		if expected, ok := source.manifest[source.descriptor]; ok {
			digest := expected.Hash.New()
			digest.Write(data)
			if !bytes.Equal(digest.Sum(nil), expected.Sum) {
				return nil, ErrImportChecksum
			}
		}
		source.plan.Suggested.Manifest = true
	}
	return source, nil
}

func (source *ovfImport) openPackage(ctx context.Context, origin diskImportOrigin, name string, trusted bool) (ovfMember, error) {
	if origin.Export == (VMImportExport{}) {
		return source.openFile(origin.Path, name, trusted)
	}
	if origin.Export.HostID != "" {
		file, info, err := openReceivedVMImport(ctx, origin.Path, origin.Export.Artifact)
		if err != nil {
			return ovfMember{}, err
		}
		member := ovfMember{file: file, info: info, size: info.Size}
		source.files[name] = member
		return member, nil
	}
	file, info, artifact, err := openVMExport(origin.Export.ID)
	switch {
	case errors.Is(err, ErrExportConflict):
		return ovfMember{}, ErrImportChanged
	case err != nil:
		return ovfMember{}, fmt.Errorf("%w: %w", ErrImportSource, err)
	case artifact != origin.Export.Artifact:
		file.Close()
		return ovfMember{}, ErrImportChanged
	}
	member := ovfMember{file: file, info: info, size: info.Size}
	source.files[name] = member
	return member, nil
}

func (source *ovfImport) openFile(path, name string, trusted bool) (ovfMember, error) {
	file, info, err := openImportDisk(path)
	if err != nil {
		return ovfMember{}, err
	}
	if trusted && (info.Uid != 0 || info.Mode&0022 != 0) {
		file.Close()
		return ovfMember{}, ErrImportSource
	}
	member := ovfMember{file: file, info: info, size: info.Size}
	source.files[name] = member
	return member, nil
}

func (source *ovfImport) findManifest(dir, stem, format string, trusted bool) (string, error) {
	if format == "ovf" {
		for _, name := range []string{stem + ".mf", stem + ".MF"} {
			member, err := source.openFile(filepath.Join(dir, name), name, trusted)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", err
			}
			source.members[name] = member
		}
	}
	var manifest string
	for name := range source.members {
		if strings.EqualFold(name, stem+".mf") {
			if manifest != "" {
				return "", fmt.Errorf("%w: more than one manifest", ErrImportPackage)
			}
			manifest = name
		}
	}
	return manifest, nil
}

func readOVA(member ovfMember) (map[string]ovfMember, string, error) {
	stream := member.read()
	archive := tar.NewReader(stream)
	files := make(map[string]ovfMember)
	var descriptor string
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, "", err
		}
		name := strings.TrimPrefix(header.Name, "./")
		if header.Typeflag != tar.TypeReg || !validISOComponent(name) || strings.ContainsAny(name, ":?#") ||
			strings.TrimSpace(name) != name || len(files) >= maxOVFFiles+3 {
			return nil, "", errors.New("OVA files must be ordinary files with distinct sibling names")
		}
		for key := range header.PAXRecords {
			if strings.HasPrefix(key, "GNU.sparse.") || key == "SCHILY.realsize" {
				return nil, "", errors.New("sparse TAR members are unsupported")
			}
		}
		if _, exists := files[name]; exists {
			return nil, "", errors.New("duplicate file inside OVA")
		}
		offset, err := stream.Seek(0, io.SeekCurrent)
		if err != nil || offset%512 != 0 || header.Size <= 0 || header.Size > member.size-offset {
			return nil, "", errors.New("OVA member has an invalid offset or length")
		}
		files[name] = ovfMember{file: member.file, info: member.info, offset: offset, size: header.Size}
		if strings.EqualFold(filepath.Ext(name), ".ovf") {
			if descriptor != "" {
				return nil, "", errors.New("OVA contains multiple descriptors")
			}
			descriptor = name
		}
	}
	if descriptor == "" {
		return nil, "", errors.New("OVA descriptor is missing")
	}
	return files, descriptor, nil
}

func verifyOVFManifest(ctx context.Context, source *ovfImport) error {
	for name, expected := range source.manifest {
		digest := expected.Hash.New()
		file := source.members[name]
		written, err := io.Copy(digest, &importContextReader{ctx: ctx, reader: file.read()})
		if err != nil {
			return err
		}
		if written != file.size || !bytes.Equal(digest.Sum(nil), expected.Sum) {
			return fmt.Errorf("%w: %s", ErrImportChecksum, name)
		}
	}
	return nil
}

func ovfDiskArgument(driver string, member ovfMember) (string, string) {
	if member.offset == 0 {
		return importSource, importSource
	}
	extent := diskImportExtent{Driver: "raw", Offset: member.offset, Size: member.size}
	extent.File.Driver, extent.File.Filename = "file", importSource
	input, _ := json.Marshal(struct {
		Driver string           `json:"driver"`
		File   diskImportExtent `json:"file"`
	}{driver, extent})
	raw, _ := json.Marshal(extent)
	return "json:" + string(input), "json:" + string(raw)
}
