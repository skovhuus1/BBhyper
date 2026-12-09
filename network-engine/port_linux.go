package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	tunDevice = "/dev/net/tun"
	switchKey = "external_ids:bbhyper-bridge"
	portKey   = "external_ids:bbhyper-vm"
	switchID  = "guest-v1"
)

var vmID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func Available(ctx context.Context) bool {
	info, err := os.Stat(tunDevice)
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if _, err := ovs(ctx, "show"); err != nil {
		return false
	}
	_, err = run(ctx, "/usr/bin/ovs-appctl", "-t", "ovs-vswitchd", "version")
	return err == nil
}

// CheckExistingSwitch allows an unused switch name and verifies the settings of an existing switch.
func CheckExistingSwitch(ctx context.Context) error {
	if exists, err := switchExists(ctx); err != nil || !exists {
		return err
	}
	return checkSwitch(ctx)
}

func PreparePort(ctx context.Context, id string, vlan uint16, generation, runtimeDir string, egressKBps uint32, policy GuestPolicy) error {
	return PrepareVMPorts(ctx, id, runtimeDir, []VMPort{{VLAN: vlan, Generation: generation, EgressKBps: egressKBps, Policy: policy}})
}

func PrepareVMPorts(ctx context.Context, id, runtimeDir string, ports []VMPort) error {
	if !vmID.MatchString(id) || runtimeDir != "/run/bbhyper-guest-"+id {
		return errors.New("invalid VM runtime directory")
	}
	if err := validateVMPorts(ports); err != nil {
		return err
	}
	if len(ports) == 0 {
		return nil
	}
	uid, err := vmRuntimeUID(runtimeDir)
	if err != nil {
		return err
	}
	return WithGroupLock(ctx, GroupsDir, func() error {
		for _, port := range ports {
			if err := CheckVMGroup(GroupsDir, port.VLAN, port.Generation); err != nil {
				return err
			}
		}
		return withLock(ctx, ovsLockPath(), func() error {
			if err := ensureSwitch(ctx); err != nil {
				return err
			}
			for index, port := range ports {
				portID := VMPortID(id, port.Slot)
				err := releasePort(ctx, portID, false)
				if err == nil {
					err = createPort(ctx, portID, uid, port.VLAN, port.EgressKBps, port.Policy)
				}
				if err != nil {
					cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
					defer cancel()
					return errors.Join(err, releaseVMPorts(cleanup, id, ports[:index]))
				}
			}
			return nil
		})
	})
}

func vmRuntimeUID(runtimeDir string) (int, error) {
	var directory unix.Stat_t
	if err := unix.Lstat(runtimeDir, &directory); err != nil {
		return 0, err
	}
	if directory.Mode&unix.S_IFMT != unix.S_IFDIR || directory.Uid == 0 || directory.Uid == 65534 {
		return 0, errors.New("VM runtime directory has no dedicated user")
	}
	return int(directory.Uid), nil
}

// EnsureLiveVMPortLocked verifies or provisions one TAP without detaching an
// existing device. The caller holds WithGroupLock before locking VM definitions.
func EnsureLiveVMPortLocked(ctx context.Context, id string, port VMPort, create bool) error {
	if !vmID.MatchString(id) || !port.Valid() || port.Slot > MaxAdditionalNetworkAdapterSlot {
		return errors.New("invalid live VM network port")
	}
	if err := CheckVMGroup(GroupsDir, port.VLAN, port.Generation); err != nil {
		return err
	}
	uid, err := vmRuntimeUID("/run/bbhyper-guest-" + id)
	if err != nil {
		return err
	}
	portID := VMPortID(id, port.Slot)
	tap := TapName(portID)
	return withLock(ctx, ovsLockPath(), func() error {
		if err := ensureSwitch(ctx); err != nil {
			return err
		}
		alias, err := os.ReadFile(filepath.Join("/sys/class/net", tap, "ifalias"))
		if errors.Is(err, os.ErrNotExist) && create {
			// A stopped or interrupted process can leave its OVS row behind.
			if err := removeOVSPort(ctx, portID, tap); err != nil {
				return err
			}
			return createPort(ctx, portID, uid, port.VLAN, port.EgressKBps, port.Policy)
		}
		if err != nil {
			return err
		}
		owner, err := os.ReadFile(filepath.Join("/sys/class/net", tap, "owner"))
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(alias)) != "bbhyper:"+portID || strings.TrimSpace(string(owner)) != strconv.Itoa(uid) {
			return errors.New("the running guest does not own the TAP")
		}
		return checkLiveVMPort(ctx, portID, tap, port)
	})
}

func checkLiveVMPort(ctx context.Context, id, tap string, port VMPort) error {
	bridge, err := ovs(ctx, "port-to-br", tap)
	if err != nil {
		return err
	}
	info, err := ovs(ctx, "get", "Port", tap, portKey, "vlan_mode", "tag")
	if err != nil {
		return err
	}
	interfaceInfo, err := ovs(ctx, "get", "Interface", tap, "ofport", "ingress_policing_rate")
	if err != nil {
		return err
	}
	fields := strings.Fields(info)
	interfaceFields := strings.Fields(interfaceInfo)
	if len(interfaceFields) != 2 || interfaceFields[1] != strconv.FormatUint(uint64(port.EgressKBps)*8, 10) {
		return errors.New("the running guest TAP does not match the saved rate limit")
	}
	number, numberErr := strconv.Atoi(interfaceFields[0])
	if bridge != Switch || len(fields) != 3 || strings.Trim(fields[0], `"`) != id ||
		strings.Trim(fields[1], `"`) != "access" || fields[2] != strconv.Itoa(int(port.VLAN)) || numberErr != nil || number <= 0 {
		return errors.New("the running guest TAP does not match the requested port group")
	}
	if port.EgressKBps != 0 {
		if err := checkEgressPolicer(ctx, tap); err != nil {
			return err
		}
	}
	if port.Policy != (GuestPolicy{}) && !GuestPolicyObserved(ctx, id, port.Policy) {
		return errors.New("the running guest TAP does not match the saved traffic rules")
	}
	return nil
}

func ReleaseVMPorts(ctx context.Context, id string, ports []VMPort) error {
	if !vmID.MatchString(id) {
		return errors.New("invalid VM identifier")
	}
	if err := validateVMPorts(ports); err != nil || len(ports) == 0 {
		return err
	}
	return withLock(ctx, ovsLockPath(), func() error { return releaseVMPorts(ctx, id, ports) })
}

func releaseVMPorts(ctx context.Context, id string, ports []VMPort) error {
	var result error
	for index := len(ports) - 1; index >= 0; index-- {
		port := ports[index]
		result = errors.Join(result, releasePort(ctx, VMPortID(id, port.Slot), port.Policy != (GuestPolicy{})))
	}
	return result
}

func ReleasePort(ctx context.Context, id string, protected bool) error {
	if !vmID.MatchString(id) {
		return errors.New("invalid VM identifier")
	}
	return withLock(ctx, ovsLockPath(), func() error { return releasePort(ctx, id, protected) })
}

func ovsLockPath() string { return filepath.Join(GroupsDir, ".ovs.lock") }

func WithGroupLock(ctx context.Context, dir string, work func() error) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return withLock(ctx, filepath.Join(dir, ".lock"), work)
}

func withLock(ctx context.Context, path string, work func() error) error {
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return work()
		}
		if !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func HasVLANPort(ctx context.Context, vlan uint16) (bool, error) {
	if exists, err := switchExists(ctx); err != nil || !exists {
		return false, err
	}
	ports, err := ovs(ctx, "list-ports", Switch)
	if err != nil || ports == "" {
		return false, err
	}
	tagged, err := ovs(ctx, "--no-heading", "--data=bare", "--columns=name", "find", "Port", "tag="+strconv.Itoa(int(vlan)))
	if err != nil {
		return false, err
	}
	switchPorts := strings.Split(ports, "\n")
	for name := range strings.SplitSeq(tagged, "\n") {
		if slices.Contains(switchPorts, name) {
			return true, nil
		}
	}
	return managedUplinkUsesVLAN(ctx, switchPorts, vlan)
}

func ensureSwitch(ctx context.Context) error {
	exists, err := switchExists(ctx)
	if err != nil {
		return err
	}
	if !exists {
		_, err = ovs(ctx, "--", "add-br", Switch, "--", "set", "Bridge", Switch, switchKey+"="+switchID, "fail_mode=standalone")
		if err != nil {
			return err
		}
	}
	return checkSwitch(ctx)
}

func switchExists(ctx context.Context) (bool, error) {
	_, err := ovs(ctx, "br-exists", Switch)
	var status *exec.ExitError
	if errors.As(err, &status) && status.ExitCode() == 2 {
		return false, nil
	}
	return err == nil, err
}

func checkSwitch(ctx context.Context) error {
	settings, err := ovs(ctx, "get", "Bridge", Switch, switchKey, "controller", "fail_mode")
	if err != nil {
		return err
	}
	fields := strings.Split(settings, "\n")
	if len(fields) != 3 || strings.Trim(fields[0], `"`) != switchID ||
		fields[1] != "[]" || strings.Trim(fields[2], `"`) != "standalone" {
		return errors.New("the local virtual switch has incompatible ownership or settings")
	}
	return nil
}

func createPort(ctx context.Context, id string, uid int, vlan uint16, egressKBps uint32, policy GuestPolicy) (result error) {
	tap := TapName(id)
	req, err := unix.NewIfreq(tap)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(tunDevice, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	fd := int(file.Fd())
	req.SetUint16(unix.IFF_TAP | unix.IFF_NO_PI | unix.IFF_TUN_EXCL)
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, req); err != nil {
		return fmt.Errorf("create guest TAP: %w", err)
	}
	defer func() {
		if result != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			result = errors.Join(result, removeOVSPort(cleanup, id, tap))
			if policy != (GuestPolicy{}) {
				result = errors.Join(result, applyGuestPolicy(cleanup, id, tap, GuestPolicy{}))
			}
		}
	}()
	if err := unix.IoctlSetInt(fd, unix.TUNSETOWNER, uid); err != nil {
		return fmt.Errorf("assign guest TAP: %w", err)
	}
	if _, err := run(ctx, "/usr/sbin/ip", "link", "set", "dev", tap, "alias", "bbhyper:"+id, "up"); err != nil {
		return err
	}
	if policy != (GuestPolicy{}) {
		if err := applyGuestPolicy(ctx, id, tap, policy); err != nil {
			return err
		}
	}
	args := []string{"--", "add-port", Switch, tap, "--", "set", "Port", tap,
		"vlan_mode=access", "tag=" + strconv.Itoa(int(vlan)), portKey + "=" + id}
	if egressKBps != 0 {
		kbit := uint64(egressKBps) * 8
		burst := max(kbit/10, 64)
		// Ingress to the host's TAP is traffic sent by the guest.
		args = append(args, "--", "set", "Interface", tap,
			"ingress_policing_rate="+strconv.FormatUint(kbit, 10), "ingress_policing_burst="+strconv.FormatUint(burst, 10))
	}
	if _, err := ovs(ctx, args...); err != nil {
		return err
	}
	port, err := ovs(ctx, "get", "Interface", tap, "ofport")
	if err != nil {
		return err
	}
	if number, err := strconv.Atoi(port); err != nil || number <= 0 {
		return errors.New("Open vSwitch did not activate the guest TAP")
	}
	if egressKBps != 0 {
		if err := checkEgressPolicer(ctx, tap); err != nil {
			return err
		}
	}
	if err := unix.IoctlSetInt(fd, unix.TUNSETPERSIST, 1); err != nil {
		return fmt.Errorf("persist guest TAP: %w", err)
	}
	return nil
}

func checkEgressPolicer(ctx context.Context, tap string) error {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	retry := time.NewTicker(100 * time.Millisecond)
	defer retry.Stop()
	for {
		output, err := run(probe, "/usr/sbin/tc", "-j", "filter", "show", "dev", tap, "ingress")
		if err != nil {
			return fmt.Errorf("check the VM network limit: %w", err)
		}
		var filters []struct {
			Options struct {
				Actions []struct {
					Kind string `json:"kind"`
				} `json:"actions"`
			} `json:"options"`
		}
		if err := json.Unmarshal([]byte(output), &filters); err != nil {
			return fmt.Errorf("read the VM network limit: %w", err)
		}
		for _, filter := range filters {
			for _, action := range filter.Options.Actions {
				if action.Kind == "police" {
					return nil
				}
			}
		}
		select {
		case <-probe.Done():
			return errors.New("Open vSwitch did not apply the VM network limit")
		case <-retry.C:
		}
	}
}

func releasePort(ctx context.Context, id string, protected bool) (result error) {
	tap := TapName(id)
	path := filepath.Join("/sys/class/net", tap, "ifalias")
	alias, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && strings.TrimSpace(string(alias)) != "bbhyper:"+id {
		return errors.New("the guest TAP name is already in use")
	}
	if protected {
		defer func() { result = errors.Join(result, applyGuestPolicy(ctx, id, tap, GuestPolicy{})) }()
	}
	ovsErr := removeOVSPort(ctx, id, tap)
	if err != nil {
		return ovsErr
	}
	_, linkErr := run(ctx, "/usr/sbin/ip", "tuntap", "del", "dev", tap, "mode", "tap")
	return errors.Join(ovsErr, linkErr)
}

func removeOVSPort(ctx context.Context, id, tap string) error {
	details, err := ovs(ctx, "--if-exists", "get", "Port", tap, portKey, "_uuid")
	if err != nil || details == "" {
		return err
	}
	fields := ovsValues(details)
	if len(fields) != 2 || fields[0] != id || !vmID.MatchString(fields[1]) {
		return errors.New("the virtual switch port name is already in use")
	}
	bridge, err := ovs(ctx, "port-to-br", tap)
	if err != nil {
		return err
	}
	if bridge != Switch {
		return errors.New("the guest TAP belongs to another virtual switch")
	}
	if err := checkSwitch(ctx); err != nil {
		return err
	}
	commands, err := guestPortMirrorRemovalCommands(ctx, fields[1])
	if err != nil {
		return err
	}
	_, err = ovs(ctx, append(commands, "--", "--if-exists", "del-port", Switch, tap)...)
	if err == nil && len(commands) != 0 {
		err = discardMirrorForwardingCache(ctx)
	}
	return err
}

func ovs(ctx context.Context, args ...string) (string, error) {
	return run(ctx, "/usr/bin/ovs-vsctl", append([]string{"--timeout=3"}, args...)...)
}

func run(ctx context.Context, executable string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, executable, args...)
	command.Env = []string{"LANG=C", "LC_ALL=C", "PATH=/usr/bin:/usr/sbin:/bin:/sbin"}
	output, err := command.CombinedOutput()
	value := strings.TrimSpace(string(output))
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%s %s: %w: %s", filepath.Base(executable), args[0], err, value)
	}
	return value, nil
}
