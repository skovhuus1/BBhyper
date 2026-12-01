package container

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"virtualization-platform/compute-engine"
)

func provision(ctx context.Context, id string, input Request) (result Result, returned error) {
	if retired, err := checkRetired(id); err != nil {
		return Result{}, err
	} else if retired {
		return Result{}, ErrConflict
	}
	d, err := load(id)
	if err == nil {
		if d.Name != input.Name || d.Privileged != input.Privileged || checkConfiguration(d) != nil {
			return Result{}, ErrConflict
		}
		return Result{ID: id, State: "stopped"}, compute.SyncDefinitions(Root)
	}
	if !errors.Is(err, ErrNotFound) {
		return Result{}, err
	}
	stage := filepath.Join(Root, ".creating-"+id)
	if err := removeTree(stage); err != nil {
		return Result{}, err
	}
	d = Definition{ID: id, Version: 1, Name: input.Name, Privileged: input.Privileged, Slot: -1}
	if !d.Privileged {
		d.Slot, err = chooseSlot()
		if err != nil {
			return Result{}, err
		}
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		return Result{}, err
	}
	defer func() {
		if returned != nil {
			returned = errors.Join(returned, removeTree(stage))
		}
	}()
	if err := writeRecord(filepath.Join(stage, definitionName), d); err != nil {
		return Result{}, err
	}
	if err := compute.SyncDefinitions(Root); err != nil {
		return Result{}, err
	}
	rootfs := filepath.Join(stage, "rootfs")
	if err := os.Mkdir(rootfs, 0755); err != nil {
		return Result{}, err
	}
	if !d.Privileged {
		if err := os.Chown(rootfs, d.rangeStart(), d.rangeStart()); err != nil {
			return Result{}, err
		}
	}
	switch input.Action {
	case Create:
		template, err := templateFile(input.Template)
		if err != nil {
			return Result{}, err
		}
		defer template.Close()
		err = unpack(ctx, rootfs, d, template, true)
		if err != nil {
			return Result{}, err
		}
	case Clone:
		err := withOfflineLock(filepath.Join(Root, ".runtime-"+input.Source), func() error {
			source, err := load(input.Source)
			if err != nil {
				return err
			}
			if source.Privileged != d.Privileged {
				return ErrInvalid
			}
			if err := CheckStart(source.ID); err != nil {
				return err
			}
			state, err := runtimeState(ctx, source.ID)
			if err != nil || state != "stopped" {
				return ErrState
			}
			sourceFS := filepath.Join(Root, source.ID, "rootfs")
			if err := noMounts(sourceFS); err != nil {
				return err
			}
			cmd := taskCommand(ctx, "/usr/bin/tar", "--numeric-owner", "--one-file-system", "-cf", "-", ".")
			if !source.Privileged {
				cmd = taskCommand(ctx, "/usr/bin/lxc-usernsexec", mappedTar(source, "--numeric-owner", "--one-file-system", "-cf", "-", ".")...)
			}
			cmd.Dir = sourceFS
			data, err := cmd.StdoutPipe()
			if err != nil {
				return err
			}
			if err := cmd.Start(); err != nil {
				return err
			}
			extractErr := unpack(ctx, rootfs, d, data, false)
			data.Close()
			sourceErr := cmd.Wait()
			if extractErr != nil {
				return extractErr
			}
			if sourceErr != nil {
				return sourceErr
			}
			return nil
		})
		if err != nil {
			return Result{}, err
		}
	}
	if err := checkRootfs(rootfs); err != nil {
		return Result{}, err
	}
	if err := writeConfiguration(filepath.Join(stage, "config"), d); err != nil {
		return Result{}, err
	}
	if !d.Privileged {
		if err := allowGuestTraversal(stage, d.rangeStart()); err != nil {
			return Result{}, err
		}
	}
	if err := syncFilesystem(stage); err != nil {
		return Result{}, err
	}
	if err := os.Rename(stage, filepath.Join(Root, id)); err != nil {
		return Result{}, err
	}
	return Result{ID: id, State: "stopped"}, compute.SyncDefinitions(Root)
}

func checkRootfs(root string) error {
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return ErrTemplate
	}
	fs, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer fs.Close()
	init, err := fs.Lstat("sbin/init")
	if err != nil || (init.Mode()&os.ModeSymlink == 0 && (!init.Mode().IsRegular() || init.Mode().Perm()&0111 == 0)) {
		return ErrTemplate
	}
	return nil
}

func mappedTar(d Definition, args ...string) []string {
	span := ":0:" + strconv.Itoa(d.rangeStart()) + ":" + strconv.Itoa(slotSize)
	return append([]string{"-m", "u" + span, "-m", "g" + span, "--", "/usr/bin/tar"}, args...)
}

func unpack(ctx context.Context, root string, d Definition, data io.Reader, compressed bool) error {
	args := []string{"--numeric-owner", "--same-owner", "--preserve-permissions", "--delay-directory-restore", "-xf", "-"}
	if compressed {
		args = append([]string{"--gzip"}, args...)
	}
	binary := "/usr/bin/tar"
	if !d.Privileged {
		binary, args = "/usr/bin/lxc-usernsexec", mappedTar(d, args...)
	}
	cmd := taskCommand(ctx, binary, args...)
	cmd.Dir, cmd.Stdin = root, data
	if _, err := cmd.Output(); err != nil {
		return commandError(binary, err)
	}
	return nil
}

func removeTree(path string) error {
	if err := trustedDirectory(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := noMounts(path); err != nil {
		return err
	}
	return os.RemoveAll(path)
}

func noMounts(path string) error {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	unescape := strings.NewReplacer("\\040", " ", "\\011", "\t", "\\012", "\n", "\\134", "\\")
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		target := unescape.Replace(fields[4])
		if target == path || strings.HasPrefix(target, path+"/") {
			return ErrState
		}
	}
	return nil
}
