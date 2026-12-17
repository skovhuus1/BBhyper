package network

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	internetRuntime = "/run/bbhyper-guest-internet"
	internetReady   = internetRuntime + "/ready"
	internetPort    = "guest-internet"
)

func InternetSharingReady() bool {
	info, err := os.Stat(internetReady)
	return err == nil && info.Mode().IsRegular()
}

func PrepareInternetSharing(ctx context.Context) error {
	uid, err := vmRuntimeUID(internetRuntime)
	if err != nil {
		return err
	}
	if err := os.Remove(internetReady); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return WithGroupLock(ctx, GroupsDir, func() error {
		return withLock(ctx, ovsLockPath(), func() error {
			if err := ensureSwitch(ctx); err != nil {
				return err
			}
			if err := seedUntaggedLAN(ctx, GroupsDir, HasVLANPort); err != nil {
				return err
			}
			group, create, err := internetSharingGroup(ctx)
			if err != nil {
				return err
			}
			if err := releasePort(ctx, internetPort, false); err != nil {
				return err
			}
			if err := createPort(ctx, internetPort, uid, group.VLAN, 0, GuestPolicy{}); err != nil {
				return err
			}
			if create {
				if err := Define(GroupsDir, group); err != nil {
					cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
					defer cancel()
					return errors.Join(err, releasePort(cleanup, internetPort, false))
				}
			}
			return nil
		})
	})
}

func internetSharingGroup(ctx context.Context) (PortGroup, bool, error) {
	groups, err := Groups(GroupsDir)
	if err != nil {
		return PortGroup{}, false, err
	}
	used := make(map[uint16]bool, len(groups))
	var existing PortGroup
	for _, group := range groups {
		used[group.VLAN] = true
		if group.InternetSharing {
			if existing.VLAN != 0 {
				return PortGroup{}, false, errors.New("multiple Internet sharing port groups are configured")
			}
			existing = group
		}
	}
	if existing.VLAN != 0 {
		return existing, false, nil
	}
	for vlan := uint16(MaxVLAN); vlan > 1; vlan-- {
		if used[vlan] {
			continue
		}
		occupied, err := HasVLANPort(ctx, vlan)
		if err != nil {
			return PortGroup{}, false, err
		}
		if !occupied {
			return PortGroup{VLAN: vlan, Name: InternetSharingName, InternetSharing: true}, true, nil
		}
	}
	return PortGroup{}, false, errors.New("no free local VLAN for Internet sharing")
}

func RunInternetSharing(ctx context.Context) error {
	tap := TapName(internetPort)
	alias, err := os.ReadFile(filepath.Join("/sys/class/net", tap, "ifalias"))
	if err != nil || strings.TrimSpace(string(alias)) != "bbhyper:"+internetPort {
		return errors.New("the Internet sharing TAP is unavailable")
	}
	request, err := unix.NewIfreq(tap)
	if err != nil {
		return err
	}
	fd, err := os.OpenFile(tunDevice, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer fd.Close()
	request.SetUint16(unix.IFF_TAP | unix.IFF_NO_PI)
	if err := unix.IoctlIfreq(int(fd.Fd()), unix.TUNSETIFF, request); err != nil {
		return err
	}
	ready, notify, err := os.Pipe()
	if err != nil {
		return err
	}
	defer ready.Close()
	defer notify.Close()
	process, stop := context.WithCancel(ctx)
	defer stop()
	command := exec.CommandContext(process, internetHelper, "--netns-type=tapfd", "--ready-fd=4",
		"--disable-host-loopback", "--enable-seccomp", "--cidr=172.30.254.0/24", "3")
	command.ExtraFiles = []*os.File{fd, notify}
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	command.Cancel = func() error { return command.Process.Signal(unix.SIGTERM) }
	command.WaitDelay = 5 * time.Second
	if err := command.Start(); err != nil {
		return err
	}
	_ = notify.Close()
	_ = fd.Close()
	var response [1]byte
	_ = ready.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, err = io.ReadFull(ready, response[:])
	if err != nil || response[0] != '1' {
		stop()
		waitErr := command.Wait()
		if ctx.Err() != nil {
			return nil
		}
		return errors.Join(errors.New("the Internet sharing gateway did not become ready"), err, waitErr)
	}
	if err := os.WriteFile(internetReady, []byte("ready\n"), 0644); err != nil {
		stop()
		return errors.Join(err, command.Wait())
	}
	defer os.Remove(internetReady)
	err = command.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func StopInternetSharing(ctx context.Context) error {
	return withLock(ctx, ovsLockPath(), func() error {
		return releasePort(ctx, internetPort, false)
	})
}

// Called with the group and switch locks. Provision only a local choice.
// A physical port is never attached until the operator approves its preview.
func seedUntaggedLAN(ctx context.Context, dir string, occupied func(context.Context, uint16) (bool, error)) error {
	groups, err := Groups(dir)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if g.VLAN > 1 && !g.InternetSharing {
			return nil
		}
	}
	if _, err := ReadGroupRecord(dir, 2); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	used, err := occupied(ctx, 2)
	if err != nil || used {
		return err
	}
	return Define(dir, PortGroup{VLAN: 2, Name: "LAN"})
}
