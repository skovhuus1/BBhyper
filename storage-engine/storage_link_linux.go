package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const linkConfigs = "/etc/bbhyper/storage-links"

type linkConfig struct {
	Name     string
	Protocol string
	Path     string
	Identity string
}

func linkTransport(device string) (string, string, error) {
	path, err := filepath.EvalSymlinks("/sys/dev/block/" + device)
	if err != nil {
		return "", "", err
	}
	return inspectTransport(path, 0)
}

func inspectTransport(path string, depth int) (string, string, error) {
	if depth > 6 {
		return "", "", errors.New("invalid storage stack")
	}
	if _, err := os.Stat(filepath.Join(path, "partition")); err == nil {
		path = filepath.Dir(path)
	}
	slaves, err := os.ReadDir(filepath.Join(path, "slaves"))
	if err != nil {
		return "", "", err
	}
	if len(slaves) > 0 {
		var transport, identity string
		for _, s := range slaves {
			child, e := filepath.EvalSymlinks(filepath.Join(path, "slaves", s.Name()))
			if e != nil {
				return "", "", e
			}
			kind, id, e := inspectTransport(child, depth+1)
			if e != nil || transport != "" && (kind != transport || identity != id) {
				return "", "", errors.New("unverified multipath identity")
			}
			transport, identity = kind, id
		}
		return transport, identity, nil
	}
	if matched, _ := regexp.MatchString("^rbd[0-9]+$", filepath.Base(path)); matched {
		root := "/sys/bus/rbd/devices/" + strings.TrimPrefix(filepath.Base(path), "rbd")
		var identity string
		for _, name := range []string{"cluster_fsid", "pool", "name", "image_id"} {
			data, e := os.ReadFile(filepath.Join(root, name))
			if e != nil || len(bytes.TrimSpace(data)) == 0 {
				return "", "", errors.New("missing RBD identity")
			}
			identity += strings.TrimSpace(string(data)) + "\n"
		}
		return "rbd", identity, nil
	}
	wwid, err := os.ReadFile(filepath.Join(path, "device/wwid"))
	if err != nil || len(bytes.TrimSpace(wwid)) == 0 {
		return "", "", errors.New("missing LUN identity")
	}
	kind := scsiProtocol(path)
	if kind == "" {
		return "", "", errors.New("unknown SCSI transport")
	}
	for _, component := range strings.Split(path, "/") {
		var status, expected string
		if kind == "iscsi" && strings.HasPrefix(component, "session") {
			status = "/sys/class/iscsi_session/" + component + "/state"
			expected = "LOGGED_IN"
		} else if kind == "fc" && strings.HasPrefix(component, "rport-") {
			status = "/sys/class/fc_remote_ports/" + component + "/port_state"
			expected = "Online"
		} else {
			continue
		}
		data, e := os.ReadFile(status)
		if e != nil || strings.TrimSpace(string(data)) != expected {
			return "", "", errors.New("storage transport offline")
		}
		return kind, string(wwid), nil
	}
	return "", "", errors.New("no storage transport")
}

func scsiProtocol(path string) string {
	for _, part := range strings.Split(path, "/") {
		if ok, _ := regexp.MatchString("^session[0-9]+$", part); ok {
			return "iscsi"
		}
		if ok, _ := regexp.MatchString("^rport-[0-9]+:[0-9]+-[0-9]+$", part); ok {
			return "fc"
		}
	}
	return ""
}

func mountIdentity(fd int, write bool, fsid *string) (string, string, error) {
	info, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", fd))
	if err != nil {
		return "", "", err
	}
	match := regexp.MustCompile("(?m)^mnt_id:[ \\t]+([0-9]+)$").FindSubmatch(info)
	if len(match) != 2 {
		return "", "", errors.New("missing mount identity")
	}
	table, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return "", "", err
	}
	for _, line := range strings.Split(string(table), "\n") {
		left, right, ok := strings.Cut(line, " - ")
		a, b := strings.Fields(left), strings.Fields(right)
		if !ok || len(a) < 6 || len(b) < 3 || a[0] != string(match[1]) {
			continue
		}
		var protocol, id string
		switch b[0] {
		case "nfs", "nfs4":
			protocol, id = "nfs", b[1]
		case "cifs", "smb3":
			protocol, id = "smb", b[1]
		case "xfs", "ext4", "btrfs":
			protocol, id, err = linkTransport(a[2])
			if err != nil {
				return "", "", err
			}
		default:
			return "", "", errors.New("unsupported filesystem")
		}
		var stat unix.Statfs_t
		if err = unix.Fstatfs(fd, &stat); err != nil {
			return "", "", err
		}
		if write && stat.Flags&unix.ST_RDONLY != 0 {
			return "", "", errors.New("read only")
		}
		if protocol != "smb" && protocol != "nfs" {
			if protocol == "rbd" {
				*fsid, _, _ = strings.Cut(id, "\n")
			}
			id += LocalFilesystemFingerprint(stat)
		}
		return protocol, fmt.Sprintf("%x", sha256.Sum256([]byte(b[0]+"\n"+id+"\n"+a[3]))), nil
	}
	return "", "", errors.New("no mounted filesystem")
}

func probeLink(c linkConfig, write bool) (StorageLink, string, error) {
	report := StorageLink{Name: c.Name, Protocol: c.Protocol, State: "unavailable"}
	if !report.Valid() || !filepath.IsAbs(c.Path) || filepath.Clean(c.Path) != c.Path || c.Path == "/" {
		return report, "", errors.New("invalid storage link")
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, c.Path, &unix.OpenHow{Flags: unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return report, "", err
	}
	defer unix.Close(fd)
	var child, parent unix.Statx_t
	if unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &child) != nil || unix.Statx(fd, "..", 0, unix.STATX_MNT_ID, &parent) != nil || child.Mnt_id == parent.Mnt_id {
		return report, "", errors.New("not a mount point")
	}
	var fsid string
	kind, identity, err := mountIdentity(fd, write, &fsid)
	if err != nil {
		return report, "", err
	}
	if kind != c.Protocol || c.Identity != "" && c.Identity != identity {
		report.State = "changed"
		return report, "", errors.New("different transport or source")
	}
	if write {
		token := make([]byte, 4096)
		if _, err = rand.Read(token); err != nil {
			return report, "", err
		}
		filename := fmt.Sprintf(".bbh-test-%x", token[:16])
		f, e := unix.Openat(fd, filename, unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_RDWR|unix.O_CLOEXEC, 0600)
		if e != nil {
			return report, "", e
		}
		file := os.NewFile(uintptr(f), filename)
		actual := make([]byte, len(token))
		_, e = file.Write(token)
		if e == nil {
			e = file.Sync()
		}
		if e == nil {
			_, e = file.ReadAt(actual, 0)
		}
		err = errors.Join(e, file.Close(), unix.Unlinkat(fd, filename, 0))
		if err != nil || !bytes.Equal(actual, token) {
			return report, "", errors.Join(err, errors.New("storage probe failed"))
		}
	}
	var stat unix.Statfs_t
	if err = unix.Fstatfs(fd, &stat); err != nil {
		return report, "", err
	}
	if stat.Blocks == 0 || stat.Bsize <= 0 || stat.Bavail > stat.Blocks {
		return report, "", errors.New("invalid capacity")
	}
	report.Capacity = stat.Blocks * uint64(stat.Bsize)
	report.Free = stat.Bavail * uint64(stat.Bsize)
	report.State = "online"
	if kind == "rbd" {
		report.Health = cephHealth(fsid)
	}
	return report, identity, nil
}

func StorageLinkCommand(args []string) error {
	if os.Geteuid() != 0 || len(args) < 2 || !linkName.MatchString(args[1]) {
		return errors.New("storage-link register NAME PROTOCOL MOUNT | check NAME | forget NAME")
	}
	path := filepath.Join(linkConfigs, args[1]+".json")
	if len(args) == 4 && args[0] == "register" {
		c := linkConfig{Name: args[1], Protocol: args[2], Path: args[3]}
		report, id, err := probeLink(c, true)
		if err != nil {
			return err
		}
		c.Identity = id
		if err = os.MkdirAll(linkConfigs, 0700); err != nil {
			return err
		}
		dir, e := os.Open(linkConfigs)
		if e != nil {
			return e
		}
		defer dir.Close()
		if e = unix.Flock(int(dir.Fd()), unix.LOCK_EX); e != nil {
			return e
		}
		if names, e := filepath.Glob(filepath.Join(linkConfigs, "*.json")); e != nil || len(names) >= 32 {
			return errors.New("storage link limit reached")
		}
		f, err := os.CreateTemp(linkConfigs, ".pending-")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		err = json.NewEncoder(f).Encode(c)
		if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
			return err
		}
		if err = os.Link(f.Name(), path); err != nil {
			return err
		}
		if err = dir.Sync(); err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	if len(args) == 2 && args[0] == "forget" {
		return os.Remove(path)
	}
	if len(args) != 2 || args[0] != "check" {
		return errors.New("invalid storage-link operation")
	}
	c, err := loadLink(path)
	if err != nil {
		return err
	}
	report, _, err := probeLink(c, true)
	return errors.Join(err, json.NewEncoder(os.Stdout).Encode(report))
}

func loadLink(path string) (linkConfig, error) {
	var c linkConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if json.Unmarshal(data, &c) != nil || c.Name+".json" != filepath.Base(path) || !pathRevision.MatchString(c.Identity) {
		return c, errors.New("invalid link record")
	}
	return c, nil
}

type linkObservation struct {
	config  linkConfig
	report  StorageLink
	started time.Time
	running bool
}

var linkMu sync.Mutex
var observations = map[string]*linkObservation{}

// A disconnected hard NFS mount may block indefinitely in statfs. Never
// block the inventory request or start a second probe while one is stuck.
func ObserveStorageLinks() []StorageLink {
	entries, err := os.ReadDir(linkConfigs)
	if err != nil {
		return nil
	}
	linkMu.Lock()
	defer linkMu.Unlock()
	var result []StorageLink
	seen := map[string]bool{}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") || len(result) >= 32 {
			continue
		}
		c, e := loadLink(filepath.Join(linkConfigs, entry.Name()))
		if e != nil {
			continue
		}
		missing := StorageLink{Name: c.Name, Protocol: c.Protocol, State: "unavailable"}
		if !missing.Valid() {
			continue
		}
		seen[c.Name] = true
		item := observations[c.Name]
		if item == nil {
			if len(observations) >= 32 {
				result = append(result, missing)
				continue
			}
			item = &linkObservation{config: c, report: missing}
			observations[c.Name] = item
		}
		if !item.running && (item.config != c || time.Since(item.started) > 10*time.Second) {
			if item.config != c || time.Since(item.started) > 30*time.Second {
				item.report = missing
			}
			item.started = time.Now()
			item.config = c
			item.running = true
			go func() {
				r, _, _ := probeLink(c, false)
				linkMu.Lock()
				item.report = r
				item.running = false
				linkMu.Unlock()
			}()
		}
		if item.config != c || time.Since(item.started) > 30*time.Second {
			result = append(result, missing)
		} else {
			result = append(result, item.report)
		}
	}
	for name, item := range observations {
		if !seen[name] && !item.running {
			delete(observations, name)
		}
	}
	return result
}

func cephHealth(fsid string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/ceph", "--name", "client.bbh-observer", "--conf", "/etc/ceph/ceph.conf", "--keyring", "/etc/ceph/ceph.client.bbh-observer.keyring", "status", "--format", "json")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	cmd.WaitDelay = time.Second
	data, e := cmd.Output()
	if e != nil {
		return "unknown"
	}
	return cephStatus(fsid, data)
}
func cephStatus(fsid string, data []byte) string {
	var status struct {
		FSID   string
		Health struct{ Status string }
	}
	if json.Unmarshal(data, &status) != nil || fsid == "" || !strings.EqualFold(status.FSID, fsid) {
		return "unknown"
	}
	switch status.Health.Status {
	case "HEALTH_OK":
		return "ok"
	case "HEALTH_WARN":
		return "warning"
	case "HEALTH_ERR":
		return "error"
	}
	return "unknown"
}
