package storage

import (
	"errors"
	"os"
	"path/filepath"
)

var ErrVMStateLayout = errors.New("the VM state directory does not match the managed layout")

// ManagedVMStateDirectory resolves the regular and DynamicUser layouts without allowing aliases to another guest.
func ManagedVMStateDirectory(root *os.Root, directory, id string) (string, error) {
	if !operationID.MatchString(id) {
		return "", ErrVMStateLayout
	}
	name := "bbhyper-guest-" + id
	private := filepath.Join("private", name)
	public, err := statVMState(root, name)
	if err != nil {
		return "", err
	}
	privateParent, err := statVMState(root, "private")
	if err != nil {
		return "", err
	}
	if privateParent != nil && !privateParent.IsDir() {
		return "", ErrVMStateLayout
	}
	privateInfo, err := statVMState(root, private)
	if err != nil {
		return "", err
	}
	target := name
	switch {
	case public == nil || public.Mode()&os.ModeSymlink != 0:
		if public != nil {
			link, err := root.Readlink(name)
			if err != nil {
				return "", err
			}
			if link != private && link != filepath.Join(directory, private) {
				return "", ErrVMStateLayout
			}
		}
		if privateInfo == nil {
			return "", nil
		}
		if !privateInfo.IsDir() {
			return "", ErrVMStateLayout
		}
		target = private
	case !public.IsDir() || privateInfo != nil:
		return "", ErrVMStateLayout
	}
	return target, nil
}

func statVMState(root *os.Root, path string) (os.FileInfo, error) {
	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return info, err
}
