package compute

import (
	"context"
	"os"
	"path/filepath"
	"regexp"

	"golang.org/x/sys/unix"
)

var chainName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,249}$`)

// ConvertQCOWChain imports the visible state of an offline external snapshot
// chain. Parents are explicitly supplied nearest first, including the base.
func ConvertQCOWChain(ctx context.Context, leaf string, parents []string, target string) (DiskConversion, error) {
	if len(parents) == 0 || len(parents) > 31 {
		return DiskConversion{}, ErrImportSource
	}
	paths := append([]string{leaf}, parents...)
	files := make([]*os.File, len(paths))
	stats := make([]unix.Stat_t, len(paths))
	seen := map[string]bool{}
	var capacity uint64
	for i, path := range paths {
		name := filepath.Base(path)
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Dir(path) != filepath.Dir(leaf) || !chainName.MatchString(name) || seen[name] {
			return DiskConversion{}, ErrImportSource
		}
		seen[name] = true
		file, info, err := openImportDisk(path)
		if err != nil {
			return DiskConversion{}, err
		}
		defer file.Close()
		if info.Nlink != 1 || info.Mode&0022 != 0 || info.Uid != uint32(os.Geteuid()) {
			return DiskConversion{}, ErrImportSource
		}
		files[i], stats[i] = file, info
	}
	for i, file := range files {
		sandbox := diskToolSandbox{}
		if i+1 < len(files) {
			sandbox.expectedBacking = filepath.Base(paths[i+1])
		}
		img, err := sandbox.inspectDisk(ctx, []*os.File{file}, "qcow2", importSource, importSource, false)
		if err != nil {
			return DiskConversion{}, err
		}
		if i > 0 && img.VirtualSize != capacity {
			return DiskConversion{}, ErrImportFormat
		}
		capacity = img.VirtualSize
	}
	input := openDiskImport{file: files[0], info: stats[0], driver: "qcow2", format: "qcow2", argument: "/chain/" + filepath.Base(leaf),
		sandbox: diskToolSandbox{chain: files, expectedBacking: filepath.Base(parents[0])}}
	input.checkBeforePublish = func() error {
		for i, path := range paths {
			var now unix.Stat_t
			if unix.Lstat(path, &now) != nil || importDiskRevision(now) != importDiskRevision(stats[i]) {
				return ErrImportChanged
			}
		}
		return nil
	}
	return convertOpenDisk(ctx, input, capacity, target)
}
