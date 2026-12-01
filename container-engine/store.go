package container

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"virtualization-platform/compute-engine"
)

const definitionName = "bbhyper.json"

func definitions() ([]Definition, error) {
	entries, err := os.ReadDir(Root)
	if err != nil {
		return nil, err
	}
	result := make([]Definition, 0)
	allocated := [slots]bool{}
	for _, entry := range entries {
		if !compute.ValidID(entry.Name()) {
			continue
		}
		d, err := load(entry.Name())
		if err != nil {
			return nil, err
		}
		if !d.Privileged {
			if allocated[d.Slot] {
				return nil, ErrConflict
			}
			allocated[d.Slot] = true
		}
		result = append(result, d)
	}
	return result, nil
}

func chooseSlot() (int, error) {
	existing, err := definitions()
	if err != nil {
		return -1, err
	}
	used := [slots]bool{}
	for _, d := range existing {
		if !d.Privileged {
			used[d.Slot] = true
		}
	}
	entries, err := os.ReadDir(Root)
	if err != nil {
		return -1, err
	}
	for _, entry := range entries {
		prefix, id, valid := strings.Cut(entry.Name(), "-")
		if !valid || (prefix != ".creating" && prefix != ".removing") || !compute.ValidID(id) {
			continue
		}
		stage := filepath.Join(Root, entry.Name())
		if err := trustedDirectory(stage); err != nil {
			return -1, err
		}
		var definition Definition
		if err := readRecord(filepath.Join(stage, definitionName), &definition); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if _, err := os.Lstat(filepath.Join(stage, "rootfs")); errors.Is(err, os.ErrNotExist) {
					continue
				}
			}
			return -1, err
		}
		if !definition.valid(id) {
			return -1, ErrConflict
		}
		if !definition.Privileged {
			used[definition.Slot] = true
		}
	}
	for slot, reserved := range used {
		if !reserved {
			return slot, nil
		}
	}
	return -1, ErrCapacity
}

func load(id string) (Definition, error) {
	var d Definition
	if !compute.ValidID(id) {
		return d, ErrInvalid
	}
	path := filepath.Join(Root, id)
	if err := trustedDirectory(path); errors.Is(err, os.ErrNotExist) {
		return d, ErrNotFound
	} else if err != nil {
		return d, err
	}
	if err := readRecord(filepath.Join(path, definitionName), &d); err != nil {
		return d, err
	}
	if !d.valid(id) {
		return d, ErrConflict
	}
	return d, nil
}

func readRecord(path string, target any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !rootOwned(info) || info.Mode().Perm()&0022 != 0 || info.Size() > 8192 {
		return ErrConflict
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, target); err != nil {
		return ErrConflict
	}
	return nil
}

func writeRecord(path string, value any) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".container-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := json.NewEncoder(temp).Encode(value); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return err
	}
	return compute.SyncDefinitions(filepath.Dir(path))
}

func templateFile(key string) (*os.File, error) {
	if !templateKey.MatchString(key) || trustedDirectory(TemplateDir) != nil {
		return nil, ErrTemplate
	}
	path := filepath.Join(TemplateDir, key+".tar.gz")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !rootOwned(info) || info.Mode().Perm()&0022 != 0 || info.Size() == 0 {
		return nil, ErrTemplate
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		f.Close()
		return nil, ErrTemplate
	}
	return f, nil
}

func Templates() []string {
	result := make([]string, 0)
	entries, err := os.ReadDir(TemplateDir)
	if err != nil {
		return result
	}
	for _, entry := range entries {
		key, ok := strings.CutSuffix(entry.Name(), ".tar.gz")
		if !ok {
			continue
		}
		if template, err := templateFile(key); err == nil {
			template.Close()
			result = append(result, key)
			if len(result) == MaxTemplates {
				break
			}
		}
	}
	return result
}

func (d Definition) configuration() string {
	var output strings.Builder
	fmt.Fprintf(&output, "lxc.include = /usr/share/lxc/config/common.conf\n"+
		"lxc.uts.name = bbh-%s\nlxc.rootfs.path = dir:%s\n"+
		"lxc.net.0.type = empty\nlxc.tty.max = 2\n", d.ID[:12], filepath.Join(Root, d.ID, "rootfs"))
	if !d.Privileged {
		fmt.Fprintf(&output, "lxc.include = /usr/share/lxc/config/userns.conf\n"+
			"lxc.idmap = u 0 %d %d\nlxc.idmap = g 0 %d %d\n", d.rangeStart(), slotSize, d.rangeStart(), slotSize)
	}
	return output.String()
}

func writeConfiguration(path string, d Definition) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.WriteString(f, d.configuration()); err != nil {
		return err
	}
	return f.Sync()
}

func checkConfiguration(d Definition) error {
	path := filepath.Join(Root, d.ID, "config")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !rootOwned(info) || info.Mode().Perm()&0022 != 0 || info.Size() > 8192 {
		return ErrConflict
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != d.configuration() {
		return ErrConflict
	}
	return nil
}
