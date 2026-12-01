package container

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

var poolEnd = poolStart + slots*slotSize - 1

func hasPool(contents string) (bool, error) {
	found := false
	for line := range strings.SplitSeq(contents, "\n") {
		parts := strings.Split(strings.TrimSpace(line), ":")
		if len(parts) != 3 {
			continue
		}
		start, startErr := strconv.ParseUint(parts[1], 10, 32)
		count, countErr := strconv.ParseUint(parts[2], 10, 32)
		if startErr != nil || countErr != nil || count == 0 {
			return false, ErrUnavailable
		}
		if start > uint64(poolEnd) || start+count <= poolStart {
			continue
		}
		if found || (parts[0] != "root" && parts[0] != "0") || start != poolStart || count != slots*slotSize {
			return false, fmt.Errorf("%w: subordinate IDs overlap the BBHyper range", ErrUnavailable)
		}
		found = true
	}
	return found, nil
}

func readPool(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return hasPool(string(data))
}

func Prepare(ctx context.Context) error {
	users, err := readPool("/etc/subuid")
	if err != nil {
		return err
	}
	groups, err := readPool("/etc/subgid")
	if err != nil {
		return err
	}
	if !users || !groups {
		var args []string
		interval := fmt.Sprintf("%d-%d", poolStart, poolEnd)
		if !users {
			args = append(args, "--add-subuids", interval)
		}
		if !groups {
			args = append(args, "--add-subgids", interval)
		}
		if err := exec.CommandContext(ctx, "/usr/sbin/usermod", append(args, "root")...).Run(); err != nil {
			return fmt.Errorf("reserve BBHyper container identities: %w", err)
		}
	}
	for _, directory := range []string{Root, TemplateDir, JobDir} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			return err
		}
		if err := trustedDirectory(directory); err != nil {
			return err
		}
	}
	// LXC's mapped guest root needs to traverse the storage parent. Each
	// individual container directory grants traversal to its own mapping only.
	if err := os.Chmod(Root, 0711); err != nil {
		return err
	}
	if !Available() {
		return ErrUnavailable
	}
	return nil
}

func Available() bool {
	if trustedDirectory(Root) != nil || trustedDirectory(TemplateDir) != nil {
		return false
	}
	for _, path := range []string{
		"/sys/fs/cgroup/cgroup.controllers", "/usr/bin/lxc-start", "/usr/bin/lxc-stop", "/usr/bin/lxc-info",
		"/usr/bin/lxc-freeze", "/usr/bin/lxc-unfreeze", "/usr/bin/lxc-usernsexec",
		"/usr/share/lxc/config/common.conf", "/usr/share/lxc/config/userns.conf",
	} {
		if _, err := os.Stat(path); err != nil {
			return false
		}
	}
	users, userErr := readPool("/etc/subuid")
	groups, groupErr := readPool("/etc/subgid")
	return users && groups && userErr == nil && groupErr == nil
}

func trustedDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || !rootOwned(info) || info.Mode().Perm()&0022 != 0 {
		return ErrUnavailable
	}
	return nil
}
