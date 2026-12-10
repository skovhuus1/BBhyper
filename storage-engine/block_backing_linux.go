package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func FileBlockBacking(info os.FileInfo) *BlockBacking {
	if info == nil {
		return nil
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return blockBackingForDevice("/sys", uint64(stat.Dev))
}

func blockBackingForPath(path string) *BlockBacking {
	var stat unix.Stat_t
	if !strings.HasPrefix(path, "/dev/") || unix.Stat(path, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFBLK {
		return nil
	}
	return blockBackingForDevice("/sys", stat.Rdev)
}

func blockBackingForDevice(sys string, device uint64) *BlockBacking {
	block, err := filepath.EvalSymlinks(filepath.Join(sys, "dev", "block", fmt.Sprintf("%d:%d", unix.Major(device), unix.Minor(device))))
	if err != nil {
		return nil
	}
	name := kernelBlockPath(block)
	if !validObservedBlockPath(name) {
		return nil
	}
	result := &BlockBacking{Device: name}
	var disks []string
	if collectBackingDisks(block, make(map[string]bool), &disks) {
		result.Disks = sortBackingDisks(disks)
	}
	return result
}

func kernelBlockPath(block string) string {
	event, err := os.ReadFile(filepath.Join(block, "uevent"))
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(string(event), "\n") {
		if name, ok := strings.CutPrefix(line, "DEVNAME="); ok {
			return "/dev/" + name
		}
	}
	return ""
}

func collectBackingDisks(block string, active map[string]bool, disks *[]string) bool {
	if active[block] {
		return false
	}
	active[block] = true
	defer delete(active, block)
	if _, err := os.Stat(filepath.Join(block, "partition")); err == nil {
		return collectBackingDisks(filepath.Dir(block), active, disks)
	} else if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	members := filepath.Join(block, "slaves")
	children, err := os.ReadDir(members)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	if len(children) != 0 {
		for _, child := range children {
			member, err := filepath.EvalSymlinks(filepath.Join(members, child.Name()))
			if err != nil || !collectBackingDisks(member, active, disks) {
				return false
			}
		}
		return true
	}
	name := kernelBlockPath(block)
	if strings.Contains(block, "/devices/virtual/") || !validObservedBlockPath(name) {
		return false
	}
	*disks = append(*disks, name)
	return true
}
