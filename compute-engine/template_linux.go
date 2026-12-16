package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"sync"
)

type Deployment struct {
	Name      string `json:"name"`
	Linked    bool   `json:"linked"`
	VCPUs     uint   `json:"vcpus"`
	MemoryMiB uint64 `json:"memoryMiB"`
	VLAN      uint16 `json:"vlan"`
}
type templateStore struct {
	root, definitions string
	gid               int
}

func (s templateStore) base(id string) string {
	return filepath.Join(s.root, "bbhyper-templates", id+".qcow2")
}

func (s templateStore) create(ctx context.Context, id, source string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !filepath.IsAbs(source) || info.Size()%(1<<30) != 0 || !ValidDiskGiB(uint64(info.Size()>>30)) {
		return errors.New("expected an offline raw disk sized in whole GiB")
	}
	dir := filepath.Dir(s.base(id))
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err = os.Chown(dir, 0, s.gid); err != nil {
		return err
	}
	if err = os.Chmod(dir, 0710); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, ".build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	file := filepath.Join(stage, "base")
	if out, e := exec.CommandContext(ctx, imageTool, "convert", "-f", "raw", "-O", "qcow2", source, file).CombinedOutput(); e != nil {
		return fmt.Errorf("%w: %s", e, out)
	}
	if err = os.Chown(file, 0, s.gid); err != nil {
		return err
	}
	if err = os.Chmod(file, 0440); err != nil {
		return err
	}
	return os.Link(file, s.base(id))
}

func (s templateStore) deploy(ctx context.Context, id string, batch []Deployment) ([]Definition, error) {
	if len(batch) < 1 || len(batch) > 128 {
		return nil, errors.New("expected 1 to 128 guests")
	}
	base := s.base(id)
	data, err := exec.CommandContext(ctx, imageTool, "info", "--output=json", "-f", "qcow2", base).Output()
	if err != nil {
		return nil, err
	}
	var meta struct {
		Size uint64 `json:"virtual-size"`
	}
	if err = json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	result := make([]Definition, len(batch))
	for i, x := range batch {
		d := Definition{ID: NewID(), Name: x.Name, Version: Version, VCPUs: x.VCPUs, MemoryMiB: x.MemoryMiB, DiskGiB: meta.Size >> 30, NetworkVLAN: x.VLAN}
		if x.Linked {
			d.LinkedTemplate = id
		}
		if err = d.Validate(); err != nil {
			return nil, err
		}
		result[i] = d
	}
	private := filepath.Join(s.root, "private")
	if err = os.MkdirAll(private, 0700); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(private, ".deploy-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	var jobs sync.WaitGroup
	slots := make(chan struct{}, 4)
	failures := make([]error, len(batch))
	for i, d := range result {
		jobs.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			dir := filepath.Join(stage, d.ID)
			if e := os.Mkdir(dir, 0700); e != nil {
				failures[i] = e
				return
			}
			disk := filepath.Join(dir, "disk.qcow2")
			args := []string{"convert", "-f", "qcow2", "-O", "qcow2", base, disk}
			if d.LinkedTemplate != "" {
				args = []string{"create", "-f", "qcow2", "-F", "qcow2", "-b", base, disk}
			}
			if out, e := exec.CommandContext(ctx, imageTool, args...).CombinedOutput(); e != nil {
				failures[i] = fmt.Errorf("%w: %s", e, out)
			}
		})
	}
	jobs.Wait()
	if err = errors.Join(failures...); err != nil {
		return nil, err
	}
	// Publish only fully built disks. Earlier published guests survive a late
	// error and are returned so the caller can reconcile the batch.
	for i, d := range result {
		if err = ctx.Err(); err != nil {
			return result[:i], err
		}
		name := "bbhyper-guest-" + d.ID
		dir := filepath.Join(private, name)
		link := filepath.Join(s.root, name)
		if err = unix.Renameat2(unix.AT_FDCWD, filepath.Join(stage, d.ID), unix.AT_FDCWD, dir, unix.RENAME_NOREPLACE); err != nil {
			return result[:i], err
		}
		if err = os.Symlink(dir, link); err != nil {
			os.RemoveAll(dir)
			return result[:i], err
		}
		if err = Save(s.definitions, d); err != nil {
			if _, e := os.Lstat(filepath.Join(s.definitions, d.ID+".json")); os.IsNotExist(e) {
				os.Remove(link)
				os.RemoveAll(dir)
			}
			return result[:i], err
		}
	}
	return result, nil
}

func (s templateStore) remove(id string) error {
	all, err := List(s.definitions)
	if err != nil {
		return err
	}
	for _, d := range all {
		if d.LinkedTemplate == id {
			return fmt.Errorf("template required by linked VM %s", d.ID)
		}
	}
	return os.Remove(s.base(id))
}

func Template(ctx context.Context, args []string) error {
	if len(args) < 2 || !ValidID(args[1]) {
		return errors.New("template create UUID RAW | deploy UUID | remove UUID")
	}
	group, err := user.LookupGroup("kvm")
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(group.Gid)
	if err != nil {
		return err
	}
	s := templateStore{"/var/lib", DefinitionsDir, gid}
	id := args[1]
	if args[0] == "create" && len(args) == 3 {
		return s.create(ctx, id, args[2])
	}
	var batch []Deployment
	if args[0] == "deploy" {
		dec := json.NewDecoder(os.Stdin)
		dec.DisallowUnknownFields()
		if err = dec.Decode(&batch); err != nil {
			return err
		}
	}
	return WithDefinitionLock(ctx, DefinitionsDir, true, func() error {
		switch args[0] {
		case "remove":
			return s.remove(id)
		case "deploy":
			rows, e := s.deploy(ctx, id, batch)
			return errors.Join(e, json.NewEncoder(os.Stdout).Encode(rows))
		}
		return errors.New("unknown template operation")
	})
}
